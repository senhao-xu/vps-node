package db

import (
	"strings"
	"testing"
)

func TestUpgradeHealthTrigger(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name, definition := "legacy", legacyHealthTrigger
		if changed {
			name, definition = "unknown", strings.Replace(legacyHealthTrigger, "streak=0", "streak=42", 1)
		}
		t.Run(name, func(t *testing.T) {
			d, err := Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if err := d.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec("DROP TRIGGER reset_node_health; " + definition); err != nil {
				t.Fatal(err)
			}
			err = d.Migrate(t.Context())
			if changed {
				if err == nil || !strings.Contains(err.Error(), "unsupported") {
					t.Fatalf("unexpected schema accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			schema, err := readSchema(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := baselineSchema()
			if err != nil {
				t.Fatal(err)
			}
			if schema["trigger:reset_node_health"] != expected["trigger:reset_node_health"] {
				t.Fatal("legacy trigger not replaced")
			}
		})
	}
}
