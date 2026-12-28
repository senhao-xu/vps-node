package web

import (
	"bytes"
	"crypto/ecdh"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
)

type settingField struct {
	secret   bool
	validate func(value any) (any, error)
}

var nodeSettingsSchemas = map[string]map[string]settingField{
	repo.ProtocolShadowsocks: {
		"cipher":        {validate: cipherField},
		"obfs":          {validate: optionalStringField("settings.obfs", 64)},
		"obfs_settings": {validate: objectField("settings.obfs_settings")},
		"plugin":        {validate: optionalStringField("settings.plugin", 128)},
		"plugin_opts":   {validate: optionalStringField("settings.plugin_opts", 1024)},
		"password":      {secret: true, validate: secretStringField("settings.password")},
	},
	repo.ProtocolTrojan: streamFields(true),
	repo.ProtocolVMess:  streamFields(false),
	repo.ProtocolNaive: {
		"tls.server_name": {validate: requiredStringField("settings.tls.server_name", 253)},
		"certificate":     {secret: true, validate: pemField("settings.certificate")},
		"private_key":     {secret: true, validate: pemField("settings.private_key")},
		"cert_id":         {validate: nonNegativeIntField("settings.cert_id")},
		"network":         {validate: naiveNetworkField},
	},
	repo.ProtocolVLESS: {
		"certificate":                  {secret: true, validate: pemField("settings.certificate")},
		"cert_id":                      {validate: nonNegativeIntField("settings.cert_id")},
		"tls":                          {validate: vlessTLSField},
		"tls_settings":                 {validate: objectField("settings.tls_settings")},
		"reality_settings.server_name": {validate: requiredStringField("settings.reality_settings.server_name", 253)},
		"reality_settings.server_port": {validate: portField("settings.reality_settings.server_port")},
		"reality_settings.public_key":  {validate: optionalStringField("settings.reality_settings.public_key", 128)},
		"reality_settings.short_id":    {validate: shortIDField},
		"reality_settings.allow_insecure": {
			validate: boolField("settings.reality_settings.allow_insecure"),
		},
		"flow":             {validate: flowField},
		"network":          {validate: networkField},
		"network_settings": {validate: objectField("settings.network_settings")},
		"multiplex":        {validate: objectField("settings.multiplex")},
		"utls":             {validate: objectField("settings.utls")},
		"private_key":      {secret: true, validate: pemField("settings.private_key")},
	},
	repo.ProtocolHysteria2: {
		"version":            {validate: hy2VersionField},
		"bandwidth.up":       {validate: nonNegativeIntField("settings.bandwidth.up")},
		"bandwidth.down":     {validate: nonNegativeIntField("settings.bandwidth.down")},
		"obfs.open":          {validate: boolField("settings.obfs.open")},
		"obfs.type":          {validate: obfsTypeField},
		"obfs.password":      {validate: optionalStringField("settings.obfs.password", 64)},
		"tls.server_name":    {validate: requiredStringField("settings.tls.server_name", 253)},
		"tls.allow_insecure": {validate: boolField("settings.tls.allow_insecure")},
		"hop_interval":       {validate: hopIntervalField},
		"hop_mode": {validate: func(value any) (any, error) {
			switch value {
			case "auto", "manual", "custom":
				return value, nil
			}
			return nil, errValidation("settings.hop_mode must be auto, custom or manual")
		}},
		"password":    {secret: true, validate: secretStringField("settings.password")},
		"certificate": {secret: true, validate: pemField("settings.certificate")},
		"private_key": {secret: true, validate: pemField("settings.private_key")},
		"cert_id":     {validate: nonNegativeIntField("settings.cert_id")},
	},
	repo.ProtocolAnyTLS: {
		"padding_scheme":  {validate: stringOrListField("settings.padding_scheme")},
		"tls.server_name": {validate: requiredStringField("settings.tls.server_name", 253)},
		"tls.allow_insecure": {
			validate: boolField("settings.tls.allow_insecure"),
		},
		"password":    {secret: true, validate: secretStringField("settings.password")},
		"certificate": {secret: true, validate: pemField("settings.certificate")},
		"private_key": {secret: true, validate: pemField("settings.private_key")},
		"cert_id":     {validate: nonNegativeIntField("settings.cert_id")},
	},
	repo.ProtocolSocks: {},
	repo.ProtocolHTTP: {
		"tls.server_name":    {validate: optionalStringField("settings.tls.server_name", 253)},
		"tls.allow_insecure": {validate: boolField("settings.tls.allow_insecure")},
		"certificate":        {secret: true, validate: pemField("settings.certificate")},
		"private_key":        {secret: true, validate: pemField("settings.private_key")},
		"cert_id":            {validate: nonNegativeIntField("settings.cert_id")},
	},
	repo.ProtocolSnell: {
		"psk":  {secret: true, validate: snellPSKField},
		"mode": {validate: snellModeField},
	},
}

func streamFields(requiredTLS bool) map[string]settingField {
	serverName := optionalStringField("settings.tls.server_name", 253)
	if requiredTLS {
		serverName = requiredStringField("settings.tls.server_name", 253)
	}
	return map[string]settingField{
		"tls.server_name":    {validate: serverName},
		"tls.allow_insecure": {validate: boolField("settings.tls.allow_insecure")},
		"certificate":        {secret: true, validate: pemField("settings.certificate")},
		"private_key":        {secret: true, validate: pemField("settings.private_key")},
		"cert_id":            {validate: nonNegativeIntField("settings.cert_id")},
		"network":            {validate: networkField},
		"network_settings":   {validate: objectField("settings.network_settings")},
	}
}

func (h *Handler) buildNodeSettings(protocol string, raw json.RawMessage, currentSettings string, currentSecret []byte) (string, []byte, error) {
	return h.buildNodeSettingsWithValidation(protocol, raw, currentSettings, currentSecret, false)
}

// buildNodeSettingsWithValidation builds settings for an update. When
// skipTLSValidation is true, metadata-only updates tolerate an expired or
// otherwise invalid stored certificate while still validating protocol fields.
func (h *Handler) buildNodeSettingsWithValidation(protocol string, raw json.RawMessage, currentSettings string, currentSecret []byte, skipTLSValidation bool) (string, []byte, error) {
	schema, ok := nodeSettingsSchemas[protocol]
	if !ok {
		return "", nil, errInvalid("invalid protocol")
	}
	plain := map[string]any{}
	var currentPlainJSON []byte
	if currentSettings != "" {
		if err := json.Unmarshal([]byte(currentSettings), &plain); err != nil {
			return "", nil, fmt.Errorf("decode current node settings: %w", err)
		}
		var err error
		currentPlainJSON, err = json.Marshal(plain)
		if err != nil {
			return "", nil, fmt.Errorf("normalize current node settings: %w", err)
		}
	}
	secretFields := map[string]any{}
	var currentSecretJSON []byte
	if len(currentSecret) > 0 {
		secretJSON, err := secrets.Decrypt(h.appKey, currentSecret)
		if err != nil {
			return "", nil, fmt.Errorf("decrypt current node settings: %w", err)
		}
		if err := json.Unmarshal(secretJSON, &secretFields); err != nil {
			return "", nil, fmt.Errorf("decode current node secrets: %w", err)
		}
		if secretFields == nil {
			secretFields = map[string]any{}
		}
		currentSecretJSON, err = json.Marshal(secretFields)
		if err != nil {
			return "", nil, fmt.Errorf("normalize current node secrets: %w", err)
		}
	}

	parsed := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return "", nil, errValidation("settings must be a JSON object")
		}
	}
	cert, certSet := parsed["certificate"]
	key, keySet := parsed["private_key"]
	tlsSettings := singbox.SettingMap(parsed, "tls")
	optionalTLS := protocol == repo.ProtocolHTTP || protocol == repo.ProtocolVMess
	clearTLS := optionalTLS && tlsSettings["server_name"] == "" &&
		(cert == nil || cert == "") && (key == nil || key == "")
	if clearTLS {
		delete(parsed, "certificate")
		delete(parsed, "private_key")
	}

	leaves := map[string]any{}
	if err := flattenSettings(protocol, parsed, schema, leaves); err != nil {
		return "", nil, err
	}
	if protocol == repo.ProtocolVLESS {
		if _, changed := leaves["tls"]; changed && singbox.VLESSMode(plain) != singbox.VLESSMode(leaves) {
			delete(plain, "reality_settings")
			delete(plain, "tls_settings")
			delete(plain, "flow")
			delete(plain, "cert_id")
			clear(secretFields)
		}
	}
	currentNetwork := streamNetwork(singbox.SettingString(plain, "network"))
	if next, ok := leaves["network"].(string); ok && streamNetwork(next) != currentNetwork {
		delete(plain, "network_settings")
		delete(plain, "flow")
	}
	for path, value := range leaves {
		applySetting(plain, secretFields, path, value, schema[path].secret)
	}
	if certSet && keySet {
		if _, hasCertID := leaves["cert_id"]; !hasCertID {
			delete(plain, "cert_id")
		}
	}
	if v, ok := plain["cert_id"].(int64); ok && v == 0 {
		delete(plain, "cert_id")
	}
	reality := protocol == repo.ProtocolVLESS && singbox.VLESSMode(plain) == singbox.VLESSReality
	if reality {
		// Reality carries its own handshake settings; a certificate-TLS block
		// left over from (or submitted for) another mode must never be stored.
		if _, submitted := leaves["tls_settings"]; submitted {
			return "", nil, errValidation("Reality VLESS cannot use tls_settings; switch tls to 1 first")
		}
		delete(plain, "tls_settings")
		delete(plain, "cert_id")
	}
	if certSet != keySet && !reality {
		return "", nil, errValidation(protocol + " certificate and private_key must be supplied together")
	}
	if clearTLS {
		if protocol == repo.ProtocolVMess || protocol == repo.ProtocolHTTP {
			delete(plain, "tls")
		}
		delete(plain, "cert_id")
		delete(secretFields, "certificate")
		delete(secretFields, "private_key")
	}
	if err := normaliseNodeSettings(protocol, plain, secretFields, leaves); err != nil {
		return "", nil, err
	}
	if err := validateProtocolSettingsWithTLSOption(protocol, plain, secretFields, skipTLSValidation); err != nil {
		return "", nil, err
	}

	settingsBytes, err := json.Marshal(plain)
	if err != nil {
		return "", nil, err
	}
	if currentSettings != "" && len(currentPlainJSON) > 0 && bytes.Equal(currentPlainJSON, settingsBytes) {
		settingsBytes = []byte(currentSettings)
	}
	if len(secretFields) == 0 {
		return string(settingsBytes), nil, nil
	}
	secretBytes, err := json.Marshal(secretFields)
	if err != nil {
		return "", nil, err
	}
	if len(currentSecret) > 0 && len(currentSecretJSON) > 0 && bytes.Equal(currentSecretJSON, secretBytes) {
		// Reuse the persisted ciphertext when the normalized secret plaintext is
		// unchanged. Fresh nonces would otherwise trip reset_node_health on
		// metadata-only updates and make hidden unhealthy nodes visible again.
		return string(settingsBytes), append([]byte(nil), currentSecret...), nil
	}
	secretEnc, err := secrets.Encrypt(h.appKey, secretBytes)
	if err != nil {
		return "", nil, err
	}
	return string(settingsBytes), secretEnc, nil
}

func flattenSettings(protocol string, input map[string]any, schema map[string]settingField, out map[string]any) error {
	var walk func(prefix string, value any) (bool, error)
	walk = func(prefix string, value any) (bool, error) {
		if field, ok := schema[prefix]; ok {
			normalized, err := field.validate(value)
			if err != nil {
				return false, err
			}
			out[prefix] = normalized
			return true, nil
		}
		obj, ok := value.(map[string]any)
		if !ok {
			return false, errValidation(fmt.Sprintf("unknown settings field %q for %s", prefix, protocol))
		}
		matched := false
		for key, child := range obj {
			next := key
			if prefix != "" {
				next = prefix + "." + key
			}
			childMatched, err := walk(next, child)
			if err != nil {
				return false, err
			}
			matched = matched || childMatched
		}
		if !matched {
			return false, errValidation(fmt.Sprintf("unknown settings field %q for %s", prefix, protocol))
		}
		return true, nil
	}
	for key, value := range input {
		if _, err := walk(key, value); err != nil {
			return err
		}
	}
	return nil
}

func applySetting(plain, secretFields map[string]any, path string, value any, isSecret bool) {
	target := plain
	if isSecret {
		target = secretFields
	}
	parts := strings.Split(path, ".")
	current := target
	for i, part := range parts {
		if i == len(parts)-1 {
			current[part] = value
			return
		}
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
}

func normaliseNodeSettings(protocol string, plain, secretFields map[string]any, leaves map[string]any) error {
	if protocol == repo.ProtocolHysteria2 {
		if _, explicit := leaves["hop_mode"]; !explicit && leaves["hop_interval"] == "" {
			plain["hop_mode"] = "manual"
		}
		if plain["hop_mode"] == "custom" && singbox.SettingString(plain, "hop_interval") == "" {
			return errValidation("自定义端口跳跃需要填写端口范围")
		}
	}
	if protocol != repo.ProtocolVLESS || singbox.VLESSMode(plain) != singbox.VLESSReality {
		return nil
	}
	privateKey, _ := secretFields["private_key"].(string)
	if privateKey == "" {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(privateKey)
	if err != nil || len(decoded) != 32 {
		return errValidation("settings.private_key must be a valid X25519 private key")
	}
	key, err := ecdh.X25519().NewPrivateKey(decoded)
	if err != nil {
		return errValidation("settings.private_key must be a valid X25519 private key")
	}
	publicKey := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	if supplied, ok := leaves["reality_settings.public_key"].(string); ok && supplied != "" && supplied != publicKey {
		return errValidation("settings.reality_settings.public_key does not match private_key")
	}
	applySetting(plain, secretFields, "reality_settings.public_key", publicKey, false)
	return nil
}

func validateProtocolSettings(protocol string, plain, secretFields map[string]any) error {
	return validateProtocolSettingsWithTLSOption(protocol, plain, secretFields, false)
}

func validateProtocolSettingsWithTLSOption(protocol string, plain, secretFields map[string]any, skipTLSValidation bool) error {
	switch protocol {
	case repo.ProtocolShadowsocks:
		cipher, _ := plain["cipher"].(string)
		if !singbox.SSMethodSupported(cipher) {
			return errValidation("settings.cipher is required and must be a supported managed shadowsocks cipher (2022-blake3-aes-128-gcm or 2022-blake3-aes-256-gcm)")
		}
	case repo.ProtocolNaive:
		network := singbox.SettingString(plain, "network")
		if network != "" && network != "tcp" && network != "udp" {
			return errValidation("settings.network must be tcp or udp for NaiveProxy")
		}
		if len(singbox.SettingMap(plain, "network_settings")) != 0 {
			return errValidation("NaiveProxy does not accept network_settings")
		}
		if skipTLSValidation {
			return nil
		}
		return validateTLSMaterial(protocol, plain, secretFields)
	case repo.ProtocolVMess, repo.ProtocolTrojan, repo.ProtocolVLESS:
		if err := validateTransport(protocol, plain); err != nil {
			return err
		}
		if skipTLSValidation {
			return nil
		}
		if protocol == repo.ProtocolVMess && plain["tls"] == nil && len(secretFields) == 0 {
			return nil
		}
		if protocol != repo.ProtocolVLESS {
			return validateTLSMaterial(protocol, plain, secretFields)
		}
		switch singbox.VLESSMode(plain) {
		case singbox.VLESSPlain:
			if len(secretFields) != 0 || plain["reality_settings"] != nil || plain["tls_settings"] != nil {
				return errValidation("plaintext VLESS cannot use TLS or Reality settings")
			}
			return nil
		case singbox.VLESSTLS:
			if plain["reality_settings"] != nil {
				return errValidation("TLS mode cannot use Reality settings")
			}
			settings := singbox.StreamTLS(protocol, plain)
			for field, value := range settings {
				switch field {
				case "server_name":
					if _, err := requiredStringField("tls_settings.server_name", 253)(value); err != nil {
						return err
					}
				case "allow_insecure":
					if _, err := boolField("tls_settings.allow_insecure")(value); err != nil {
						return err
					}
				default:
					return errValidation("unknown VLESS TLS setting")
				}
			}
			return validateTLSMaterial(protocol, map[string]any{"tls": settings}, secretFields)
		}
		if secretFields["certificate"] != nil {
			return errValidation("Reality does not accept a TLS certificate")
		}
		privateKey, _ := secretFields["private_key"].(string)
		decoded, err := base64.RawURLEncoding.DecodeString(privateKey)
		if err != nil || len(decoded) != 32 {
			return errValidation("settings.private_key must be a valid X25519 private key")
		}
		if _, err := ecdh.X25519().NewPrivateKey(decoded); err != nil {
			return errValidation("settings.private_key must be a valid X25519 private key")
		}
		serverName, _ := nestingString(plain, "reality_settings", "server_name")
		if serverName == "" || len(serverName) > 253 {
			return errValidation("settings.reality_settings.server_name must contain at least one server name")
		}
		if shortID, _ := nestingString(plain, "reality_settings", "short_id"); shortID != "" {
			decoded, err := hex.DecodeString(shortID)
			if err != nil || len(decoded) > 8 {
				return errValidation("settings.reality_settings.short_id must be an even-length hexadecimal string of at most 16 characters")
			}
		}
	case repo.ProtocolHysteria2, repo.ProtocolAnyTLS:
		if skipTLSValidation {
			return nil
		}
		return validateTLSMaterial(protocol, plain, secretFields)
	case repo.ProtocolHTTP:
		// TLS is optional: only a node that actually requests it (a server
		// name or a certificate/key) must carry the complete, matching pair;
		// otherwise the node is a plaintext HTTP proxy.
		name, _ := nestingString(plain, "tls", "server_name")
		certificate, certOK := secretFields["certificate"].(string)
		privateKey, keyOK := secretFields["private_key"].(string)
		if name == "" && !(certOK && certificate != "") && !(keyOK && privateKey != "") {
			return nil
		}
		if skipTLSValidation {
			return nil
		}
		return validateTLSMaterial(protocol, plain, secretFields)
	case repo.ProtocolSocks:
		return nil
	case repo.ProtocolSnell:
		psk, _ := secretFields["psk"].(string)
		if len(psk) < 12 || len(psk) > 255 {
			return errValidation("settings.psk must be a string of 12-255 characters")
		}
		mode, _ := plain["mode"].(string)
		if !singbox.SnellModeSupported(mode) {
			return errValidation("settings.mode must be one of default, unshaped or unsafe-raw")
		}
		return nil
	default:
		return errInvalid("invalid protocol")
	}
	return nil
}

func validateTLSMaterial(protocol string, plain, secretFields map[string]any) error {
	name, _ := nestingString(plain, "tls", "server_name")
	certificate, certOK := secretFields["certificate"].(string)
	privateKey, keyOK := secretFields["private_key"].(string)
	if name == "" || !certOK || !keyOK || certificate == "" || privateKey == "" {
		return errValidation(protocol + " requires tls.server_name, certificate and private_key")
	}
	pair, err := tls.X509KeyPair([]byte(certificate), []byte(privateKey))
	if err != nil || len(pair.Certificate) == 0 {
		return errValidation(protocol + " certificate and private_key must match")
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || cert.NotBefore.After(time.Now()) || cert.NotAfter.Before(time.Now()) || cert.VerifyHostname(name) != nil {
		return errValidation(protocol + " certificate does not cover tls.server_name")
	}
	return nil
}

func nestingString(m map[string]any, path ...string) (string, bool) {
	var current any = m
	for _, key := range path {
		obj, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		current, ok = obj[key]
		if !ok {
			return "", false
		}
	}
	s, ok := current.(string)
	return s, ok
}

func cipherField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || !singbox.SSMethodSupported(s) {
		return nil, errValidation("settings.cipher must be a supported managed shadowsocks cipher (2022-blake3-aes-128-gcm or 2022-blake3-aes-256-gcm)")
	}
	return s, nil
}

func optionalStringField(field string, maxLen int) func(any) (any, error) {
	return func(value any) (any, error) {
		s, ok := value.(string)
		if !ok || len(s) > maxLen {
			return nil, errValidation(fmt.Sprintf("%s must be a string of at most %d characters", field, maxLen))
		}
		return s, nil
	}
}

func requiredStringField(field string, maxLen int) func(any) (any, error) {
	return func(value any) (any, error) {
		s, ok := value.(string)
		if !ok || s == "" || len(s) > maxLen {
			return nil, errValidation(fmt.Sprintf("%s must be a non-empty string of at most %d characters", field, maxLen))
		}
		return s, nil
	}
}

func secretStringField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		s, ok := value.(string)
		if !ok || len(s) < 1 || len(s) > 256 {
			return nil, errValidation(field + " must be a string of 1-256 characters")
		}
		return s, nil
	}
}

func pemField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		s, ok := value.(string)
		if !ok || s == "" || len(s) > 256*1024 {
			return nil, errValidation(field + " must be a non-empty PEM string")
		}
		return s, nil
	}
}

func objectField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, errValidation(field + " must be an object")
		}
		return obj, nil
	}
}

func boolField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		b, ok := value.(bool)
		if !ok {
			return nil, errValidation(field + " must be a boolean")
		}
		return b, nil
	}
}

func nonNegativeIntField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		f, ok := value.(float64)
		if !ok || f < 0 || f >= float64(1<<63) || f != math.Trunc(f) {
			return nil, errValidation(field + " must be a non-negative integer")
		}
		return int64(f), nil
	}
}

func portField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		f, ok := value.(float64)
		if !ok || f < 1 || f > 65535 || f != math.Trunc(f) {
			return nil, errValidation(field + " must be an integer between 1 and 65535")
		}
		return int64(f), nil
	}
}

func vlessTLSField(value any) (any, error) {
	f, ok := value.(float64)
	if !ok || (f != 0 && f != 1 && f != 2) {
		return nil, errValidation("settings.tls must be 0 (none), 1 (TLS) or 2 (Reality)")
	}
	return int64(f), nil
}

func hy2VersionField(value any) (any, error) {
	f, ok := value.(float64)
	if !ok || f != 2 {
		return nil, errValidation("settings.version must be 2 for hysteria2")
	}
	return int64(2), nil
}

func flowField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || (s != "" && s != "xtls-rprx-vision") {
		return nil, errValidation("settings.flow must be empty or xtls-rprx-vision")
	}
	return s, nil
}

func naiveNetworkField(value any) (any, error) {
	if value != "tcp" && value != "udp" {
		return nil, errValidation("NaiveProxy network must be tcp or udp")
	}
	return value, nil
}

var grpcServiceName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

func validateTransport(protocol string, settings map[string]any) error {
	network := singbox.SettingString(settings, "network")
	if protocol == repo.ProtocolVLESS && singbox.SettingString(settings, "flow") != "" && singbox.VLESSFlow(settings) == "" {
		return errValidation("Vision requires TCP with TLS or Reality")
	}
	if network == "" || network == "tcp" {
		return nil
	}
	if network == "httpupgrade" && protocol != repo.ProtocolVLESS {
		return errValidation("HTTPUpgrade requires VLESS")
	}
	opts := singbox.SettingMap(settings, "network_settings")
	if network == "grpc" {
		if len(opts) != 1 || !grpcServiceName.MatchString(singbox.SettingString(opts, "service_name")) {
			return errValidation("gRPC requires a valid network_settings.service_name")
		}
		return nil
	}
	for field, value := range opts {
		s, ok := value.(string)
		if !ok || strings.ContainsAny(s, " \t\r\n") {
			return errValidation("invalid transport setting")
		}
		switch field {
		case "path":
			if len(s) > 1024 || !strings.HasPrefix(s, "/") || strings.ContainsAny(s, "?#%") {
				return errValidation("transport path must start with / and contain no query, fragment or escapes")
			}
			if _, err := url.ParseRequestURI(s); err != nil {
				return errValidation("invalid transport path")
			}
		case "host":
			if len(s) > 253 || strings.ContainsAny(s, "/@?#") {
				return errValidation("invalid transport host")
			}
		default:
			return errValidation("unknown transport setting")
		}
	}
	return nil
}

func streamNetwork(network string) string {
	if network == "" {
		return "tcp"
	}
	return network
}

func networkField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || (s != "" && s != "tcp" && s != "ws" && s != "grpc" && s != "httpupgrade") {
		return nil, errValidation("settings.network must be tcp, ws, grpc or httpupgrade")
	}
	return s, nil
}

func obfsTypeField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || (s != "" && s != "salamander") {
		return nil, errValidation("settings.obfs.type must be empty or salamander")
	}
	return s, nil
}

func shortIDField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || len(s) > 16 {
		return nil, errValidation("settings.reality_settings.short_id must be a hexadecimal string of at most 16 characters")
	}
	if s == "" {
		return s, nil
	}
	decoded, err := hex.DecodeString(s)
	if err != nil || len(decoded) > 8 {
		return nil, errValidation("settings.reality_settings.short_id must be an even-length hexadecimal string of at most 16 characters")
	}
	return s, nil
}

func stringOrListField(field string) func(any) (any, error) {
	return func(value any) (any, error) {
		switch v := value.(type) {
		case string:
			return v, nil
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				s, ok := item.(string)
				if !ok {
					return nil, errValidation(field + " must be a string or an array of strings")
				}
				out = append(out, s)
			}
			return out, nil
		default:
			return nil, errValidation(field + " must be a string or an array of strings")
		}
	}
}

var hopPortsPattern = regexp.MustCompile(`^(\d+)-(\d+)$`)

func hopIntervalField(value any) (any, error) {
	s, ok := value.(string)
	if !ok {
		return nil, errValidation("settings.hop_interval must be a start-end string such as 30000-40000")
	}
	if s == "" {
		return s, nil
	}
	if err := validateHopPorts(s); err != nil {
		return nil, err
	}
	return s, nil
}

func validateHopPorts(s string) error {
	m := hopPortsPattern.FindStringSubmatch(s)
	if m == nil {
		return errValidation("settings.hop_interval format must be start-end, for example 30000-40000")
	}
	start, errStart := strconv.Atoi(m[1])
	end, errEnd := strconv.Atoi(m[2])
	if errStart != nil || errEnd != nil || start < 1 || end > 65535 || start > end {
		return errValidation("settings.hop_interval ports must be within 1-65535 with start not greater than end")
	}
	return nil
}

func snellPSKField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || len(s) < 12 || len(s) > 255 {
		return nil, errValidation("settings.psk must be a string of 12-255 characters")
	}
	return s, nil
}

func snellModeField(value any) (any, error) {
	s, ok := value.(string)
	if !ok || !singbox.SnellModeSupported(s) {
		return nil, errValidation("settings.mode must be one of default, unshaped or unsafe-raw")
	}
	return s, nil
}
