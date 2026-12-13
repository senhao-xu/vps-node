package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
	"vps-node/internal/warp"
)

type warpAccountSecrets struct {
	PrivateKey  string `json:"private_key"`
	AccessToken string `json:"access_token"`
	LicenseKey  string `json:"license_key"`
}

type warpAccountDTO struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	DeviceID      string `json:"device_id"`
	Reserved      string `json:"reserved"`
	AddressV4     string `json:"address_v4"`
	AddressV6     string `json:"address_v6"`
	PeerPublicKey string `json:"peer_public_key"`
	Endpoint      string `json:"endpoint"`
	EndpointPort  int    `json:"endpoint_port"`
	Status        string `json:"status"`
	HasLicense    bool   `json:"has_license"`
	// LicenseError is set on the register endpoint when the WARP+ key was
	// refused: the account persists as free tier and the reason surfaces here.
	LicenseError string `json:"license_error,omitempty"`
	BoundNodeID  *int64 `json:"bound_node_id"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

func toWarpAccountDTO(acc repo.WarpAccount, boundNodeID int64, hasLicense bool) warpAccountDTO {
	dto := warpAccountDTO{
		ID:            acc.ID,
		Name:          acc.Name,
		DeviceID:      acc.DeviceID,
		Reserved:      acc.Reserved,
		AddressV4:     acc.AddressV4,
		AddressV6:     acc.AddressV6,
		PeerPublicKey: acc.PeerPublicKey,
		Endpoint:      acc.Endpoint,
		EndpointPort:  acc.EndpointPort,
		Status:        acc.Status,
		HasLicense:    hasLicense,
		CreatedAt:     rfc3339(acc.CreatedAt),
		UpdatedAt:     rfc3339(acc.UpdatedAt),
	}
	if boundNodeID > 0 {
		dto.BoundNodeID = &boundNodeID
	}
	return dto
}

func (h *Handler) handleWarpAccountList(w http.ResponseWriter, r *http.Request) {
	accounts, err := h.repo.ListWarpAccounts(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	bindings, err := h.repo.ListWarpAccountBindings(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	dtos := make([]warpAccountDTO, 0, len(accounts))
	for _, acc := range accounts {
		hasLicense := false
		if secrets, err := decodeWarpSecrets(h.appKey, acc.SecretEnc); err == nil {
			hasLicense = secrets.LicenseKey != ""
		}
		dtos = append(dtos, toWarpAccountDTO(acc, bindings[acc.ID], hasLicense))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": dtos})
}

func (h *Handler) handleWarpAccountCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		DeviceID      string `json:"device_id"`
		PrivateKey    string `json:"private_key"`
		AccessToken   string `json:"access_token"`
		LicenseKey    string `json:"license_key"`
		ClientID      string `json:"client_id"`
		Reserved      string `json:"reserved"`
		AddressV4     string `json:"address_v4"`
		AddressV6     string `json:"address_v6"`
		PeerPublicKey string `json:"peer_public_key"`
		Endpoint      string `json:"endpoint"`
		EndpointPort  *int   `json:"endpoint_port"`
		Profile       string `json:"profile"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(req.Profile) != "" {
		parsed, err := parseWarpProfile(req.Profile)
		if err != nil {
			writeErr(w, errValidation(err.Error()))
			return
		}
		if req.PrivateKey == "" {
			req.PrivateKey = parsed.PrivateKey
		}
		if req.AddressV4 == "" {
			req.AddressV4 = parsed.AddressV4
		}
		if req.AddressV6 == "" {
			req.AddressV6 = parsed.AddressV6
		}
		if req.PeerPublicKey == "" {
			req.PeerPublicKey = parsed.PeerPublicKey
		}
		if req.Endpoint == "" {
			req.Endpoint = parsed.Endpoint
		}
		if req.EndpointPort == nil && parsed.EndpointPort != 0 {
			req.EndpointPort = &parsed.EndpointPort
		}
		if req.ClientID == "" {
			req.ClientID = parsed.ClientID
		}
	}
	acc, err := h.buildWarpAccount(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	id, err := h.repo.CreateWarpAccount(r.Context(), acc)
	if err != nil {
		writeErr(w, err)
		return
	}
	created, err := h.repo.GetWarpAccount(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	hasLicense := false
	if secrets, err := decodeWarpSecrets(h.appKey, created.SecretEnc); err == nil {
		hasLicense = secrets.LicenseKey != ""
	}
	httpx.WriteJSON(w, http.StatusCreated, toWarpAccountDTO(created, 0, hasLicense))
}

func (h *Handler) handleWarpAccountUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	current, err := h.repo.GetWarpAccount(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Name          *string `json:"name"`
		DeviceID      *string `json:"device_id"`
		PrivateKey    *string `json:"private_key"`
		AccessToken   *string `json:"access_token"`
		LicenseKey    *string `json:"license_key"`
		ClientID      *string `json:"client_id"`
		Reserved      *string `json:"reserved"`
		AddressV4     *string `json:"address_v4"`
		AddressV6     *string `json:"address_v6"`
		PeerPublicKey *string `json:"peer_public_key"`
		Endpoint      *string `json:"endpoint"`
		EndpointPort  *int    `json:"endpoint_port"`
		Status        *string `json:"status"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}

	secrets, err := decodeWarpSecrets(h.appKey, current.SecretEnc)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.PrivateKey != nil {
		secrets.PrivateKey = strings.TrimSpace(*req.PrivateKey)
	}
	if req.AccessToken != nil {
		secrets.AccessToken = strings.TrimSpace(*req.AccessToken)
	}
	if req.LicenseKey != nil {
		secrets.LicenseKey = strings.TrimSpace(*req.LicenseKey)
	}

	patch := repo.NewWarpAccount{
		Name:          current.Name,
		DeviceID:      current.DeviceID,
		Reserved:      current.Reserved,
		AddressV4:     current.AddressV4,
		AddressV6:     current.AddressV6,
		PeerPublicKey: current.PeerPublicKey,
		Endpoint:      current.Endpoint,
		EndpointPort:  current.EndpointPort,
	}
	if req.Name != nil {
		patch.Name = strings.TrimSpace(*req.Name)
	}
	if req.DeviceID != nil {
		patch.DeviceID = strings.TrimSpace(*req.DeviceID)
	}
	if req.ClientID != nil {
		reserved, err := reservedFromClientID(strings.TrimSpace(*req.ClientID))
		if err != nil {
			writeErr(w, errValidation(err.Error()))
			return
		}
		patch.Reserved = reserved
	}
	if req.Reserved != nil {
		patch.Reserved = strings.TrimSpace(*req.Reserved)
	}
	if req.AddressV4 != nil {
		patch.AddressV4 = strings.TrimSpace(*req.AddressV4)
	}
	if req.AddressV6 != nil {
		patch.AddressV6 = strings.TrimSpace(*req.AddressV6)
	}
	if req.PeerPublicKey != nil {
		patch.PeerPublicKey = strings.TrimSpace(*req.PeerPublicKey)
	}
	if req.Endpoint != nil {
		patch.Endpoint = strings.TrimSpace(*req.Endpoint)
	}
	if req.EndpointPort != nil {
		patch.EndpointPort = *req.EndpointPort
	}
	if req.Status != nil {
		switch *req.Status {
		case repo.WarpAccountStatusActive, repo.WarpAccountStatusPaused, repo.WarpAccountStatusRevoked:
		default:
			writeErr(w, errValidation("status must be active, paused or revoked"))
			return
		}
	}
	if err := validateWarpAccountFields(patch, secrets.PrivateKey); err != nil {
		writeErr(w, err)
		return
	}
	secretEnc, err := encodeWarpSecrets(h.appKey, secrets)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.UpdateWarpAccountAndBump(r.Context(), id, patch, req.Status, secretEnc); err != nil {
		writeErr(w, err)
		return
	}
	updated, err := h.repo.GetWarpAccount(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	boundNodeID, err := h.repo.GetWarpAccountBoundNodeID(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	hasLicense := false
	if secrets, err := decodeWarpSecrets(h.appKey, updated.SecretEnc); err == nil {
		hasLicense = secrets.LicenseKey != ""
	}
	httpx.WriteJSON(w, http.StatusOK, toWarpAccountDTO(updated, boundNodeID, hasLicense))
}

func (h *Handler) handleWarpAccountDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.DeleteWarpAccount(r.Context(), id); err != nil {
		if errors.Is(err, repo.ErrWarpAccountBound) {
			writeErr(w, errConflict("unbind the node using this warp account first"))
			return
		}
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

// buildWarpAccount validates the create request and seals its secrets.
func (h *Handler) buildWarpAccount(req struct {
	Name          string `json:"name"`
	DeviceID      string `json:"device_id"`
	PrivateKey    string `json:"private_key"`
	AccessToken   string `json:"access_token"`
	LicenseKey    string `json:"license_key"`
	ClientID      string `json:"client_id"`
	Reserved      string `json:"reserved"`
	AddressV4     string `json:"address_v4"`
	AddressV6     string `json:"address_v6"`
	PeerPublicKey string `json:"peer_public_key"`
	Endpoint      string `json:"endpoint"`
	EndpointPort  *int   `json:"endpoint_port"`
	Profile       string `json:"profile"`
}) (repo.NewWarpAccount, error) {
	acc := repo.NewWarpAccount{
		Name:          strings.TrimSpace(req.Name),
		DeviceID:      strings.TrimSpace(req.DeviceID),
		Reserved:      strings.TrimSpace(req.Reserved),
		AddressV4:     strings.TrimSpace(req.AddressV4),
		AddressV6:     strings.TrimSpace(req.AddressV6),
		PeerPublicKey: strings.TrimSpace(req.PeerPublicKey),
		Endpoint:      strings.TrimSpace(req.Endpoint),
	}
	privateKey := strings.TrimSpace(req.PrivateKey)
	if req.ClientID != "" && acc.Reserved == "" {
		reserved, err := reservedFromClientID(strings.TrimSpace(req.ClientID))
		if err != nil {
			return acc, errValidation(err.Error())
		}
		acc.Reserved = reserved
	}
	if acc.Endpoint == "" {
		acc.Endpoint = warp.DefaultEndpointHost
	}
	if req.EndpointPort != nil {
		acc.EndpointPort = *req.EndpointPort
	} else {
		acc.EndpointPort = warp.DefaultEndpointPort
	}
	if err := validateWarpAccountFields(acc, privateKey); err != nil {
		return acc, err
	}
	secretEnc, err := encodeWarpSecrets(h.appKey, &warpAccountSecrets{
		PrivateKey:  privateKey,
		AccessToken: strings.TrimSpace(req.AccessToken),
		LicenseKey:  strings.TrimSpace(req.LicenseKey),
	})
	if err != nil {
		return acc, err
	}
	acc.SecretEnc = secretEnc
	return acc, nil
}

func validateWarpAccountFields(acc repo.NewWarpAccount, privateKey string) error {
	if acc.Name == "" || utf8.RuneCountInString(acc.Name) > 128 {
		return errValidation("name must be 1-128 characters")
	}
	key, err := base64.StdEncoding.DecodeString(privateKey)
	if err != nil || len(key) != 32 {
		return errValidation("private_key must be base64 of 32 bytes")
	}
	pub, err := base64.StdEncoding.DecodeString(acc.PeerPublicKey)
	if err != nil || len(pub) != 32 {
		return errValidation("peer_public_key must be base64 of 32 bytes")
	}
	if acc.Reserved != "" {
		parts := strings.Split(acc.Reserved, ",")
		if len(parts) != 3 {
			return errValidation("reserved must be 3 comma-separated 0-255 bytes")
		}
		for _, part := range parts {
			v, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || v < 0 || v > 255 {
				return errValidation("reserved must be 3 comma-separated 0-255 bytes")
			}
		}
	}
	if acc.AddressV4 == "" && acc.AddressV6 == "" {
		return errValidation("at least one tunnel address (address_v4 or address_v6) is required")
	}
	if acc.AddressV4 != "" {
		p, err := netip.ParsePrefix(acc.AddressV4)
		if err != nil || !p.Addr().Is4() {
			return errValidation("address_v4 must be an IPv4 CIDR (e.g. 172.16.0.2/32)")
		}
	}
	if acc.AddressV6 != "" {
		p, err := netip.ParsePrefix(acc.AddressV6)
		if err != nil || !p.Addr().Is6() {
			return errValidation("address_v6 must be an IPv6 CIDR (e.g. 2606:4700:110::2/128)")
		}
	}
	if acc.Endpoint == "" || (net.ParseIP(acc.Endpoint) == nil && !isValidSNIHost(acc.Endpoint)) {
		return errValidation("endpoint must be a hostname or IP")
	}
	if acc.EndpointPort < 1 || acc.EndpointPort > 65535 {
		return errValidation("endpoint_port must be 1-65535")
	}
	return nil
}

// reservedFromClientID converts Cloudflare's base64 client_id into the
// 3 comma-separated reserved bytes sing-box expects.
func reservedFromClientID(clientID string) (string, error) {
	if clientID == "" {
		return "", nil
	}
	decoded, err := base64.StdEncoding.DecodeString(clientID)
	if err != nil {
		return "", fmt.Errorf("client_id must be base64")
	}
	if len(decoded) != 3 {
		return "", fmt.Errorf("client_id must decode to 3 bytes")
	}
	parts := make([]string, len(decoded))
	for i, b := range decoded {
		parts[i] = strconv.Itoa(int(b))
	}
	return strings.Join(parts, ","), nil
}

type parsedWarpProfile struct {
	PrivateKey    string
	AddressV4     string
	AddressV6     string
	PeerPublicKey string
	Endpoint      string
	EndpointPort  int
	ClientID      string
}

// parseWarpProfile accepts a wgcf-profile.conf (WireGuard INI) or a
// wgcf-identity.json dump. The INI form carries no client_id (standard
// clients cannot express it), so profiles imported that way have empty
// reserved bytes — the admin fills client_id separately when needed.
func parseWarpProfile(profile string) (parsedWarpProfile, error) {
	trimmed := strings.TrimSpace(profile)
	if strings.HasPrefix(trimmed, "{") {
		return parseWarpIdentityJSON(trimmed)
	}
	return parseWarpINI(trimmed)
}

func parseWarpINI(profile string) (parsedWarpProfile, error) {
	parsed := parsedWarpProfile{}
	section := ""
	for _, line := range strings.Split(profile, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[]")
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return parsed, fmt.Errorf("profile line is not KEY = VALUE: %q", line)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch strings.ToLower(section) {
		case "interface":
			switch key {
			case "privatekey":
				parsed.PrivateKey = value
			case "address":
				for _, rawAddr := range strings.Split(value, ",") {
					addr := strings.TrimSpace(rawAddr)
					if addr == "" {
						continue
					}
					if normalized, isV6, ok := normalizeWarpTunnelCIDR(addr); ok {
						if isV6 {
							parsed.AddressV6 = normalized
						} else {
							parsed.AddressV4 = normalized
						}
					}
				}
			}
		case "peer":
			switch key {
			case "publickey":
				parsed.PeerPublicKey = value
			case "endpoint":
				host, portText, err := net.SplitHostPort(value)
				if err != nil {
					parsed.Endpoint = value
					break
				}
				parsed.Endpoint = host
				if port, err := strconv.Atoi(portText); err == nil {
					parsed.EndpointPort = port
				}
			}
		}
	}
	if parsed.PrivateKey == "" {
		return parsed, fmt.Errorf("profile must carry an Interface PrivateKey")
	}
	return parsed, nil
}

func parseWarpIdentityJSON(profile string) (parsedWarpProfile, error) {
	parsed := parsedWarpProfile{}
	var doc struct {
		Config struct {
			ClientID  string `json:"client_id"`
			Interface struct {
				Addresses struct {
					V4 string `json:"v4"`
					V6 string `json:"v6"`
				} `json:"addresses"`
			} `json:"interface"`
			Peers []struct {
				PublicKey string `json:"public_key"`
				Endpoint  struct {
					Host  string `json:"host"`
					V4    string `json:"v4"`
					V6    string `json:"v6"`
					Port  any    `json:"port"`
					Ports []int  `json:"ports"`
				} `json:"endpoint"`
			} `json:"peers"`
		} `json:"config"`
		PrivateKey string `json:"private_key"`
	}
	if err := json.Unmarshal([]byte(profile), &doc); err != nil {
		return parsed, fmt.Errorf("profile must be a wgcf INI file or wgcf identity JSON")
	}
	parsed.PrivateKey = doc.PrivateKey
	if parsed.PrivateKey == "" {
		return parsed, fmt.Errorf("identity JSON must carry private_key")
	}
	parsed.ClientID = doc.Config.ClientID
	if v4, isV6, ok := normalizeWarpTunnelCIDR(doc.Config.Interface.Addresses.V4); ok && !isV6 {
		parsed.AddressV4 = v4
	} else {
		parsed.AddressV4 = strings.TrimSpace(doc.Config.Interface.Addresses.V4)
	}
	if v6, isV6, ok := normalizeWarpTunnelCIDR(doc.Config.Interface.Addresses.V6); ok && isV6 {
		parsed.AddressV6 = v6
	} else {
		parsed.AddressV6 = strings.TrimSpace(doc.Config.Interface.Addresses.V6)
	}
	if len(doc.Config.Peers) > 0 {
		peer := doc.Config.Peers[0]
		parsed.PeerPublicKey = peer.PublicKey
		rawEndpoint := strings.TrimSpace(peer.Endpoint.Host)
		if rawEndpoint == "" {
			rawEndpoint = strings.TrimSpace(peer.Endpoint.V4)
		}
		if rawEndpoint == "" {
			rawEndpoint = strings.TrimSpace(peer.Endpoint.V6)
		}
		if host, portText, err := net.SplitHostPort(rawEndpoint); err == nil {
			parsed.Endpoint = host
			if port, err := strconv.Atoi(portText); err == nil && port > 0 && port <= 65535 {
				parsed.EndpointPort = port
			}
		} else {
			parsed.Endpoint = strings.Trim(rawEndpoint, "[]")
		}
		switch p := peer.Endpoint.Port.(type) {
		case float64:
			if int(p) > 0 {
				parsed.EndpointPort = int(p)
			}
		case string:
			if port, err := strconv.Atoi(p); err == nil && port > 0 {
				parsed.EndpointPort = port
			}
		}
		if parsed.EndpointPort == 0 && len(peer.Endpoint.Ports) > 0 && peer.Endpoint.Ports[0] > 0 {
			parsed.EndpointPort = peer.Endpoint.Ports[0]
		}
	}
	return parsed, nil
}

func normalizeWarpTunnelCIDR(raw string) (cidr string, isV6 bool, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, false
	}
	if prefix, err := netip.ParsePrefix(raw); err == nil {
		return prefix.String(), prefix.Addr().Is6(), true
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		if addr.Is6() {
			return netip.PrefixFrom(addr, 128).String(), true, true
		}
		return netip.PrefixFrom(addr, 32).String(), false, true
	}
	return "", false, false
}

func encodeWarpSecrets(appKey []byte, s *warpAccountSecrets) ([]byte, error) {
	buf, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return secrets.Encrypt(appKey, buf)
}

func decodeWarpSecrets(appKey []byte, enc []byte) (*warpAccountSecrets, error) {
	s := &warpAccountSecrets{}
	if len(enc) == 0 {
		return s, nil
	}
	plain, err := secrets.Decrypt(appKey, enc)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(plain, s); err != nil {
		return nil, err
	}
	return s, nil
}

// warpExits resolves the WARP exits for the active nodes of one server.
// Paused or revoked accounts are emitted as Disabled so sing-box fail-closes
// WARP-targeted traffic (action: reject) instead of leaking to direct. A
// missing, undecryptable, or structurally incomplete account degrades that
// node safely so one bad account never breaks the whole config build.
func (h *Handler) warpExits(ctx context.Context, active []repo.Node) ([]singbox.WarpExit, error) {
	exits := []singbox.WarpExit{}
	for _, n := range active {
		if n.ChainWarpAccountID == nil {
			continue
		}
		acc, err := h.repo.GetWarpAccount(ctx, *n.ChainWarpAccountID)
		if err != nil {
			continue
		}
		if acc.Status != repo.WarpAccountStatusActive {
			exits = append(exits, singbox.WarpExit{
				EntryNodeID: n.ID,
				Disabled:    true,
			})
			continue
		}
		secrets, err := decodeWarpSecrets(h.appKey, acc.SecretEnc)
		if err != nil || secrets.PrivateKey == "" || acc.PeerPublicKey == "" {
			continue
		}
		var reserved []int
		if acc.Reserved != "" {
			parts := strings.Split(acc.Reserved, ",")
			if len(parts) == 3 {
				validReserved := true
				for _, part := range parts {
					v, err := strconv.Atoi(strings.TrimSpace(part))
					if err != nil || v < 0 || v > 255 {
						validReserved = false
						break
					}
					reserved = append(reserved, v)
				}
				if !validReserved {
					reserved = nil
				}
			}
		}
		port := acc.EndpointPort
		if port < 1 || port > 65535 {
			port = warp.DefaultEndpointPort
		}
		address := []string{}
		for _, raw := range []string{acc.AddressV4, acc.AddressV6} {
			if cidr, _, ok := normalizeWarpTunnelCIDR(raw); ok {
				address = append(address, cidr)
			}
		}
		if len(address) == 0 {
			continue
		}
		peerAddress := strings.TrimSpace(acc.Endpoint)
		if peerAddress == "" {
			peerAddress = warp.DefaultEndpointHost
		}
		exits = append(exits, singbox.WarpExit{
			EntryNodeID:   n.ID,
			Address:       address,
			PrivateKey:    secrets.PrivateKey,
			Reserved:      reserved,
			PeerPublicKey: acc.PeerPublicKey,
			PeerAddress:   peerAddress,
			PeerPort:      port,
			MTU:           1280,
		})
	}
	return exits, nil
}
