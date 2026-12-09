package web

import (
	"testing"

	"vps-node/internal/repo"
)

func TestFlattenSettingsRejectsUnknownKeys(t *testing.T) {
	schema := nodeSettingsSchemas[repo.ProtocolShadowsocks]
	cases := []struct {
		name    string
		input   map[string]any
		wantErr bool
	}{
		{"unknown scalar", map[string]any{"evil": "x"}, true},
		{"unknown nil", map[string]any{"evil": nil}, true},
		{"unknown empty object", map[string]any{"evil": map[string]any{}}, true},
		{"unknown nested empty object", map[string]any{"evil": map[string]any{"deep": map[string]any{}}}, true},
		{"empty settings", map[string]any{}, false},
		{"known leaf", map[string]any{"obfs": "plain"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := map[string]any{}
			err := flattenSettings(repo.ProtocolShadowsocks, tc.input, schema, out)
			if tc.wantErr && err == nil {
				t.Fatalf("expected unknown-field error, got none (out=%v)", out)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestFlattenSettingsVLESSDottedSchema(t *testing.T) {
	schema := nodeSettingsSchemas[repo.ProtocolVLESS]

	out := map[string]any{}
	if err := flattenSettings(repo.ProtocolVLESS, map[string]any{"reality_settings": map[string]any{}}, schema, out); err == nil {
		t.Fatal("empty reality_settings object must be reported as an unknown settings field")
	}

	out = map[string]any{}
	err := flattenSettings(repo.ProtocolVLESS, map[string]any{
		"reality_settings": map[string]any{"server_name": "example.com"},
		"tls":              float64(2),
	}, schema, out)
	if err != nil {
		t.Fatalf("dotted schema keys must resolve: %v", err)
	}
	if out["reality_settings.server_name"] != "example.com" || out["tls"] != int64(2) {
		t.Fatalf("unexpected leaves: %v", out)
	}
}
