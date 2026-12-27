package web

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
)

const maxPEMLength = 256 * 1024

type tlsCertificateDTO struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Domains   []string `json:"domains"`
	Issuer    string   `json:"issuer"`
	NotBefore string   `json:"not_before"`
	NotAfter  string   `json:"not_after"`
	NodeCount int      `json:"node_count"`
	NodeIDs   []int64  `json:"node_ids"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

type parsedCertMeta struct {
	domains   []string
	issuer    string
	notBefore time.Time
	notAfter  time.Time
	leaf      *x509.Certificate
}

func parseAndValidateCertificate(certPEM, keyPEM string, now time.Time) (parsedCertMeta, error) {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" || keyPEM == "" {
		return parsedCertMeta{}, errValidation("certificate and private_key are required")
	}
	if len(certPEM) > maxPEMLength || len(keyPEM) > maxPEMLength {
		return parsedCertMeta{}, errValidation("certificate or private_key is too large")
	}
	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil || len(pair.Certificate) == 0 {
		return parsedCertMeta{}, errValidation("certificate and private_key do not match or are invalid PEM")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return parsedCertMeta{}, errValidation("invalid X.509 certificate")
	}
	if leaf.NotAfter.Before(now) {
		return parsedCertMeta{}, errValidation("certificate has already expired")
	}
	seen := map[string]bool{}
	domains := []string{}
	addDomain := func(s string) {
		s = strings.TrimSpace(strings.ToLower(s))
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		domains = append(domains, s)
	}
	for _, dns := range leaf.DNSNames {
		addDomain(dns)
	}
	for _, ip := range leaf.IPAddresses {
		addDomain(ip.String())
	}
	if len(domains) == 0 {
		addDomain(leaf.Subject.CommonName)
	}
	sort.Strings(domains)
	issuer := strings.TrimSpace(leaf.Issuer.CommonName)
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = strings.TrimSpace(leaf.Issuer.Organization[0])
	}
	return parsedCertMeta{
		domains:   domains,
		issuer:    issuer,
		notBefore: leaf.NotBefore.UTC(),
		notAfter:  leaf.NotAfter.UTC(),
		leaf:      leaf,
	}, nil
}

func validateCertName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return "", errValidation("certificate name must be 1-64 characters")
	}
	return name, nil
}

func nodeCertID(protocolSettings string) int64 {
	if protocolSettings == "" {
		return 0
	}
	var m map[string]any
	if json.Unmarshal([]byte(protocolSettings), &m) != nil {
		return 0
	}
	switch v := m["cert_id"].(type) {
	case float64:
		if v > 0 && v == float64(int64(v)) {
			return int64(v)
		}
	}
	return 0
}

func (h *Handler) boundNodesByCert(ctx context.Context) (map[int64][]int64, error) {
	nodes, err := h.repo.ListAllNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64][]int64{}
	for _, n := range nodes {
		if cid := nodeCertID(n.ProtocolSettings); cid > 0 {
			out[cid] = append(out[cid], n.ID)
		}
	}
	return out, nil
}

func toTLSCertificateDTO(c repo.TLSCertificate, nodeIDs []int64) tlsCertificateDTO {
	if nodeIDs == nil {
		nodeIDs = []int64{}
	}
	domains := c.Domains
	if domains == nil {
		domains = []string{}
	}
	return tlsCertificateDTO{
		ID:        c.ID,
		Name:      c.Name,
		Domains:   domains,
		Issuer:    c.Issuer,
		NotBefore: c.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:  c.NotAfter.UTC().Format(time.RFC3339),
		NodeCount: len(nodeIDs),
		NodeIDs:   nodeIDs,
		CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: c.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (h *Handler) decryptCertificatePEM(c repo.TLSCertificate) (string, string, error) {
	certPlain, err := secrets.Decrypt(h.appKey, c.CertEnc)
	if err != nil {
		return "", "", fmt.Errorf("decrypt certificate %d: %w", c.ID, err)
	}
	keyPlain, err := secrets.Decrypt(h.appKey, c.KeyEnc)
	if err != nil {
		return "", "", fmt.Errorf("decrypt certificate key %d: %w", c.ID, err)
	}
	return string(certPlain), string(keyPlain), nil
}

func (h *Handler) injectCertificateSettings(ctx context.Context, certID *int64, raw json.RawMessage) (json.RawMessage, error) {
	// Never trust a caller-supplied settings.cert_id: only the validated
	// top-level certificate_id field may bind a node to a vault certificate.
	hasRaw := len(raw) > 0 && string(raw) != "null"
	var obj map[string]any
	if hasRaw {
		if err := json.Unmarshal(raw, &obj); err != nil {
			if certID != nil && *certID > 0 {
				return nil, errValidation("settings must be a JSON object")
			}
			return raw, nil
		}
		if _, exists := obj["cert_id"]; exists {
			delete(obj, "cert_id")
			if certID == nil || *certID <= 0 {
				encoded, err := json.Marshal(obj)
				if err != nil {
					return nil, err
				}
				return encoded, nil
			}
		}
	}
	if certID == nil || *certID <= 0 {
		return raw, nil
	}
	cert, err := h.repo.GetTLSCertificate(ctx, *certID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, errValidation("unknown certificate_id")
		}
		return nil, err
	}
	certPEM, keyPEM, err := h.decryptCertificatePEM(cert)
	if err != nil {
		return nil, err
	}
	if obj == nil {
		obj = map[string]any{}
	}
	obj["certificate"] = certPEM
	obj["private_key"] = keyPEM
	obj["cert_id"] = cert.ID
	encoded, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func (h *Handler) handleCertificateList(w http.ResponseWriter, r *http.Request) {
	certs, err := h.repo.ListTLSCertificates(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	bound, err := h.boundNodesByCert(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	items := make([]tlsCertificateDTO, 0, len(certs))
	for _, c := range certs {
		items = append(items, toTLSCertificateDTO(c, bound[c.ID]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) handleCertificateCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"private_key"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name, err := validateCertName(req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	meta, err := parseAndValidateCertificate(req.Certificate, req.PrivateKey, h.repo.CurrentTime())
	if err != nil {
		writeErr(w, err)
		return
	}
	certEnc, err := secrets.Encrypt(h.appKey, []byte(strings.TrimSpace(req.Certificate)))
	if err != nil {
		writeErr(w, err)
		return
	}
	keyEnc, err := secrets.Encrypt(h.appKey, []byte(strings.TrimSpace(req.PrivateKey)))
	if err != nil {
		writeErr(w, err)
		return
	}
	id, err := h.repo.CreateTLSCertificate(r.Context(), repo.NewTLSCertificate{
		Name:      name,
		Domains:   meta.domains,
		Issuer:    meta.issuer,
		NotBefore: meta.notBefore,
		NotAfter:  meta.notAfter,
		CertEnc:   certEnc,
		KeyEnc:    keyEnc,
	})
	if err != nil {
		if errors.Is(err, repo.ErrConflict) {
			writeErr(w, errConflict("certificate name already exists"))
			return
		}
		writeErr(w, err)
		return
	}
	created, err := h.repo.GetTLSCertificate(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toTLSCertificateDTO(created, nil))
}

type certificateApplyError struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	Error    string `json:"error"`
}

func (h *Handler) handleCertificateUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	existing, err := h.repo.GetTLSCertificate(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Certificate string  `json:"certificate"`
		PrivateKey  string  `json:"private_key"`
		SyncNodes   bool    `json:"sync_nodes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name := existing.Name
	if req.Name != nil {
		name, err = validateCertName(*req.Name)
		if err != nil {
			writeErr(w, err)
			return
		}
	}
	hasCert := strings.TrimSpace(req.Certificate) != ""
	hasKey := strings.TrimSpace(req.PrivateKey) != ""
	if hasCert != hasKey {
		writeErr(w, errValidation("certificate and private_key must be supplied together"))
		return
	}
	var updated repo.TLSCertificate
	if hasCert {
		meta, err := parseAndValidateCertificate(req.Certificate, req.PrivateKey, h.repo.CurrentTime())
		if err != nil {
			writeErr(w, err)
			return
		}
		certEnc, err := secrets.Encrypt(h.appKey, []byte(strings.TrimSpace(req.Certificate)))
		if err != nil {
			writeErr(w, err)
			return
		}
		keyEnc, err := secrets.Encrypt(h.appKey, []byte(strings.TrimSpace(req.PrivateKey)))
		if err != nil {
			writeErr(w, err)
			return
		}
		updated, err = h.repo.UpdateTLSCertificate(r.Context(), id, repo.NewTLSCertificate{
			Name:      name,
			Domains:   meta.domains,
			Issuer:    meta.issuer,
			NotBefore: meta.notBefore,
			NotAfter:  meta.notAfter,
			CertEnc:   certEnc,
			KeyEnc:    keyEnc,
		})
		if err != nil {
			if errors.Is(err, repo.ErrConflict) {
				writeErr(w, errConflict("certificate name already exists"))
				return
			}
			writeErr(w, err)
			return
		}
	} else {
		updated, err = h.repo.RenameTLSCertificate(r.Context(), id, name)
		if err != nil {
			if errors.Is(err, repo.ErrConflict) {
				writeErr(w, errConflict("certificate name already exists"))
				return
			}
			writeErr(w, err)
			return
		}
	}
	synced := 0
	var failed []certificateApplyError
	if hasCert && req.SyncNodes {
		synced, failed, err = h.applyCertificateToNodes(r.Context(), updated, nil)
		if err != nil {
			writeErr(w, err)
			return
		}
	}
	bound, err := h.boundNodesByCert(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if failed == nil {
		failed = []certificateApplyError{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"certificate":  toTLSCertificateDTO(updated, bound[updated.ID]),
		"synced_nodes": synced,
		"failed_nodes": failed,
	})
}

func (h *Handler) handleCertificateApply(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	cert, err := h.repo.GetTLSCertificate(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		NodeIDs []int64 `json:"node_ids"`
	}
	if _, err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	applied, failed, err := h.applyCertificateToNodes(r.Context(), cert, dedupeIDs(req.NodeIDs))
	if err != nil {
		writeErr(w, err)
		return
	}
	if failed == nil {
		failed = []certificateApplyError{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"applied": applied,
		"failed":  failed,
	})
}

func (h *Handler) applyCertificateToNodes(ctx context.Context, cert repo.TLSCertificate, targetNodeIDs []int64) (int, []certificateApplyError, error) {
	certPEM, keyPEM, err := h.decryptCertificatePEM(cert)
	if err != nil {
		return 0, nil, err
	}
	var nodes []repo.Node
	if len(targetNodeIDs) > 0 {
		nodes, err = h.repo.ListNodesByIDs(ctx, targetNodeIDs)
	} else {
		all, listErr := h.repo.ListAllNodes(ctx)
		if listErr != nil {
			return 0, nil, listErr
		}
		for _, n := range all {
			if nodeCertID(n.ProtocolSettings) == cert.ID {
				nodes = append(nodes, n)
			}
		}
	}
	if err != nil {
		return 0, nil, err
	}
	updates := make([]repo.NodeSecretUpdate, 0, len(nodes))
	var failed []certificateApplyError
	for _, n := range nodes {
		if !protocolSupportsTLSCert(n.Protocol, n.ProtocolSettings) {
			failed = append(failed, certificateApplyError{NodeID: n.ID, NodeName: n.Name, Error: "protocol does not use TLS certificates"})
			continue
		}
		patchRaw, err := json.Marshal(map[string]any{
			"certificate": certPEM,
			"private_key": keyPEM,
			"cert_id":     cert.ID,
		})
		if err != nil {
			return 0, nil, err
		}
		settingsJSON, secretEnc, err := h.buildNodeSettings(n.Protocol, patchRaw, n.ProtocolSettings, n.SecretEnc)
		if err != nil {
			var apiErr *apiError
			msg := err.Error()
			if errors.As(err, &apiErr) {
				msg = apiErr.Message
			}
			failed = append(failed, certificateApplyError{NodeID: n.ID, NodeName: n.Name, Error: msg})
			continue
		}
		updates = append(updates, repo.NodeSecretUpdate{
			Original:         n,
			ProtocolSettings: settingsJSON,
			SecretEnc:        secretEnc,
		})
	}
	stale, err := h.repo.UpdateNodesSecretsAndBump(ctx, cert, updates)
	if errors.Is(err, repo.ErrConflict) {
		return 0, nil, errConflict("certificate changed or was deleted during sync")
	}
	if err != nil {
		return 0, nil, err
	}
	for _, n := range stale {
		failed = append(failed, certificateApplyError{NodeID: n.ID, NodeName: n.Name, Error: "node changed or was deleted during sync"})
	}
	return len(updates) - len(stale), failed, nil
}

func protocolSupportsTLSCert(protocol, settingsJSON string) bool {
	switch protocol {
	case repo.ProtocolTrojan, repo.ProtocolNaive, repo.ProtocolHysteria2, repo.ProtocolAnyTLS:
		return true
	case repo.ProtocolVMess, repo.ProtocolHTTP:
		var plain map[string]any
		if json.Unmarshal([]byte(settingsJSON), &plain) != nil {
			return false
		}
		return singbox.SettingString(singbox.SettingMap(plain, "tls"), "server_name") != ""
	case repo.ProtocolVLESS:
		var plain map[string]any
		if json.Unmarshal([]byte(settingsJSON), &plain) != nil {
			return false
		}
		return singbox.VLESSMode(plain) == singbox.VLESSTLS
	default:
		return false
	}
}

func (h *Handler) handleCertificateDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.DeleteTLSCertificate(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}
