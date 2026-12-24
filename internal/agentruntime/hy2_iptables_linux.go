package agentruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"vps-node/internal/agentclient"
)

func xtables(ctx context.Context, bin, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = strings.NewReader(input)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w %s", bin, err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func legacyActive() bool {
	return legacyTablesActive(os.ReadFile, os.Stat)
}

func legacyTablesActive(readFile func(string) ([]byte, error), stat func(string) (os.FileInfo, error)) bool {
	needModuleCheck := false
	for _, file := range []string{"/proc/net/ip_tables_names", "/proc/net/ip6_tables_names"} {
		data, err := readFile(file)
		if err == nil && len(strings.TrimSpace(string(data))) > 0 {
			return true
		}
		if errors.Is(err, os.ErrPermission) {
			needModuleCheck = true
		}
	}
	if !needModuleCheck {
		return false
	}
	tableMods := []string{
		"iptable_nat", "iptable_filter", "iptable_mangle", "iptable_raw",
		"ip6table_nat", "ip6table_filter", "ip6table_mangle", "ip6table_raw",
	}
	for _, mod := range tableMods {
		if _, err := stat("/sys/module/" + mod); err == nil {
			return true
		}
	}
	if mods, err := readFile("/proc/modules"); err == nil {
		for line := range strings.Lines(string(mods)) {
			name, _, ok := strings.Cut(line, " ")
			if ok && slices.Contains(tableMods, name) {
				return true
			}
		}
	}
	return false
}

func iptablesMode(ctx context.Context) string {
	if legacyActive() {
		if _, err := exec.LookPath("iptables-legacy"); err == nil {
			return "iptables-legacy"
		}
	}
	version, err := xtables(ctx, "iptables", "", "--version")
	if err == nil && !strings.Contains(version, "nf_tables") {
		return "iptables-legacy"
	}
	return "iptables-nft"
}

func iptablesBinary(ctx context.Context, mode string, ipv6 bool) string {
	if ipv6 {
		mode = strings.Replace(mode, "iptables", "ip6tables", 1)
	}
	if _, err := exec.LookPath(mode); err == nil {
		return mode
	}
	// Older distributions expose the default flavor without a suffix.
	base, flavor, _ := strings.Cut(mode, "-")
	version, err := xtables(ctx, base, "", "--version")
	// During cleanup a different default flavor would remove the live chain.
	if err == nil && strings.Contains(version, "nf_tables") == (flavor == "nft") {
		return base
	}
	return mode
}

func hopChain(id int64) string {
	return "VPN_HY2_" + strconv.FormatInt(id, 10)
}

// Reconcile only our jump and chain. Never feed output from the host ruleset
// into restore. --noflush commits just this delta as a single NAT transaction.
func iptablesDelta(snapshot string, id int64, rules []agentclient.HopRule) (string, error) {
	chain := hopChain(id)
	jump := "PREROUTING -p udp -m addrtype --dst-type LOCAL -m comment --comment vps-node-hy2 -j " + chain
	var current, want []string
	exists, jumps := false, 0
	for line := range strings.Lines(snapshot) {
		line = strings.TrimSpace(strings.ReplaceAll(line, `"`, ""))
		switch {
		case line == "-N "+chain:
			exists = true
		case line == "-A "+jump:
			jumps++
		case strings.HasPrefix(line, "-A "+chain+" "):
			if !strings.Contains(line, " -m comment --comment vps-node-hy2-") {
				return "", fmt.Errorf("unmanaged rule in %s", chain)
			}
			current = append(current, line)
		case strings.HasSuffix(line, " -j "+chain) || strings.HasSuffix(line, " -g "+chain):
			return "", fmt.Errorf("unmanaged reference to %s", chain)
		}
	}
	for _, r := range rules {
		ports := strconv.Itoa(r.Start)
		if r.Start != r.End {
			ports += ":" + strconv.Itoa(r.End)
		}
		want = append(want, fmt.Sprintf("-A %s -p udp -m udp --dport %s -m comment --comment vps-node-hy2-%d -j REDIRECT --to-ports %d", chain, ports, r.NodeID, r.Port))
	}
	if !exists && len(want) == 0 {
		return "", nil
	}
	if exists && len(want) > 0 && jumps == 1 && slices.Equal(current, want) {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("*nat\n")
	for range jumps {
		fmt.Fprintln(&b, "-D", jump)
	}
	if exists {
		fmt.Fprintln(&b, "-F", chain)
	} else {
		fmt.Fprintln(&b, "-N", chain)
	}
	if len(want) == 0 {
		fmt.Fprintln(&b, "-X", chain)
	} else {
		for _, line := range want {
			fmt.Fprintln(&b, line)
		}
		fmt.Fprintln(&b, "-A", jump)
	}
	b.WriteString("COMMIT\n")
	return b.String(), nil
}

func syncIPTables(ctx context.Context, bin string, id int64, rules []agentclient.HopRule) error {
	read := func() (string, error) {
		out, err := xtables(ctx, bin, "", "-w", "2", "-t", "nat", "-S")
		if err != nil {
			return "", err
		}
		return iptablesDelta(out, id, rules)
	}
	delta, err := read()
	if err != nil || delta == "" {
		return err
	}
	if _, err := xtables(ctx, bin+"-restore", delta, "--noflush", "--wait", "2"); err != nil {
		return err
	}
	if next, err := read(); err != nil {
		return err
	} else if next != "" {
		return fmt.Errorf("%s: HY2 规则校验失败", bin)
	}
	return nil
}
