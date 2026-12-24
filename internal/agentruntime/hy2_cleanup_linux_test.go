package agentruntime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"vps-node/internal/agentclient"
)

func TestHY2PartialRestoreNamespace(t *testing.T) {
	requireHopNamespace(t)
	if os.Getenv("HY2_TEST_IPTABLES") != "iptables-nft" {
		t.Skip("requires both iptables-nft families")
	}
	for _, failed := range []string{"iptables-nft", "ip6tables-nft"} {
		t.Run(failed, func(t *testing.T) {
			const id = 791
			old := []agentclient.HopRule{{NodeID: 1, Port: 1443, Start: 17000, End: 17100}}
			next := []agentclient.HopRule{{NodeID: 2, Port: 2443, Start: 21000, End: 21100}}
			// Expose only this backend. Fail the first restore for one family
			// and let the subsequent cleanup run against the real NAT table.
			dir := t.TempDir()
			bins := []string{"iptables-nft", "ip6tables-nft"}
			for _, bin := range bins {
				if err := syncIPTables(t.Context(), bin, id, old); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := syncIPTables(context.Background(), bin, id, nil); err != nil {
						t.Error(err)
					}
				})
				for _, name := range []string{bin, bin + "-restore"} {
					real, err := exec.LookPath(name)
					if err != nil {
						t.Fatal(err)
					}
					dest := filepath.Join(dir, name)
					if name == failed+"-restore" {
						t.Setenv("HY2_RESTORE", real)
						t.Setenv("HY2_MARK", filepath.Join(dir, "failed"))
						err = os.WriteFile(dest, []byte(`#!/bin/sh
if [ ! -f "$HY2_MARK" ]; then
    : > "$HY2_MARK"
    exit 1
fi
exec "$HY2_RESTORE" "$@"
`), 0o700)
					} else {
						err = os.Symlink(real, dest)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Setenv("PATH", dir)
			status := syncHops(t.Context(), id, agentclient.HopConfig{Backend: "iptables", Rules: next})
			if status.IPv4 != (failed != bins[0]) || status.IPv6 != (failed != bins[1]) || status.Error == "" || len(status.Rules) != 1 || status.Rules[0] != next[0] {
				t.Fatalf("incorrect partial result: %+v", status)
			}
			for _, bin := range bins {
				out, err := xtables(t.Context(), bin, "", "-t", "nat", "-S")
				if err != nil || strings.Contains(out, "17000:17100") || strings.Contains(out, "21000:21100") != (bin != failed) || strings.Contains(out, hopChain(id)) != (bin != failed) {
					t.Fatalf("%s: %v, remaining rules: %s", bin, err, out)
				}
			}
		})
	}
}

func TestHY2MissingLegacyToolNamespace(t *testing.T) {
	requireHopNamespace(t)
	if os.Getenv("HY2_TEST_IPTABLES") != "iptables-legacy" {
		t.Skip("requires iptables-legacy")
	}
	const id = 792
	rules := []agentclient.HopRule{{NodeID: 1, Port: 1443, Start: 17000, End: 17100}}
	if err := syncIPTables(t.Context(), "iptables-legacy", id, rules); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	cfg := agentclient.HopConfig{Backend: "manual"}
	if status := syncHops(t.Context(), id, cfg); !strings.Contains(status.Error, "iptables-legacy") {
		t.Fatalf("expected missing legacy tool error: %+v", status)
	}
	t.Setenv("PATH", path)
	if status := syncHops(t.Context(), id, cfg); status.Error != "" {
		t.Fatal(status)
	}
	out, err := xtables(t.Context(), "iptables-legacy", "", "-t", "nat", "-S")
	if err != nil || strings.Contains(out, hopChain(id)) {
		t.Fatalf("legacy chain survived cleanup: %v %s", err, out)
	}
}

func TestLegacyNATPresentOnProcPermissionDenied(t *testing.T) {
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	noBin := func(string) (string, error) { return "", exec.ErrNotFound }
	hasBin := func(name string) (string, error) { return "/usr/sbin/" + name, nil }

	t.Run("modular kernel without iptable_nat returns false without error", func(t *testing.T) {
		read := func(path string) ([]byte, error) {
			if path == "/proc/net/ip_tables_names" {
				return nil, os.ErrPermission
			}
			if path == "/proc/modules" {
				return []byte("ip_tables 28672 0 - Live 0x0\nnf_tables 200000 0 - Live 0x0\n"), nil
			}
			return nil, os.ErrNotExist
		}
		present, err := legacyNATPresent(false, read, noStat, hasBin)
		if err != nil || present {
			t.Fatalf("got (%v, %v), want (false, nil)", present, err)
		}
		if legacyTablesActive(read, noStat) {
			t.Fatal("legacyTablesActive should be false when only ip_tables base module is loaded")
		}
	})

	t.Run("modular kernel with iptable_nat returns true without error", func(t *testing.T) {
		read := func(path string) ([]byte, error) {
			if path == "/proc/net/ip_tables_names" {
				return nil, os.ErrPermission
			}
			if path == "/proc/modules" {
				return []byte("iptable_nat 16384 0 - Live 0x0\nip_tables 28672 1 iptable_nat, Live 0x0\n"), nil
			}
			return nil, os.ErrNotExist
		}
		present, err := legacyNATPresent(false, read, noStat, noBin)
		if err != nil || !present {
			t.Fatalf("got (%v, %v), want (true, nil)", present, err)
		}
		if !legacyTablesActive(read, noStat) {
			t.Fatal("legacyTablesActive should be true when iptable_nat is loaded")
		}
	})

	t.Run("monolithic kernel falls back to legacy binary presence", func(t *testing.T) {
		read := func(path string) ([]byte, error) {
			if path == "/proc/net/ip_tables_names" {
				return nil, os.ErrPermission
			}
			return nil, os.ErrNotExist
		}
		if present, err := legacyNATPresent(false, read, noStat, hasBin); err != nil || !present {
			t.Fatalf("with binary: got (%v, %v), want (true, nil)", present, err)
		}
		if present, err := legacyNATPresent(false, read, noStat, noBin); err != nil || present {
			t.Fatalf("without binary: got (%v, %v), want (false, nil)", present, err)
		}
	})
}
