package agentruntime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/sagernet/nftables"
	"golang.org/x/sys/unix"

	"vps-node/internal/agentclient"
)

func ephemeralPortRange() (int, int) {
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err != nil {
		return 32768, 60999
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return 32768, 60999
	}
	lo, err1 := strconv.Atoi(fields[0])
	hi, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
		return 32768, 60999
	}
	return lo, hi
}

func parseBusyUDPPorts(r io.Reader, ephemeralLo, ephemeralHi int, busy map[int]bool) error {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[3] != "07" {
			continue
		}
		_, raw, ok := strings.Cut(fields[1], ":")
		if !ok {
			continue
		}
		if port, err := strconv.ParseUint(raw, 16, 16); err == nil {
			p := int(port)
			if p >= ephemeralLo && p <= ephemeralHi {
				continue
			}
			busy[p] = true
		}
	}
	return scanner.Err()
}

// Check non-ephemeral unconnected UDP sockets in our network namespace.
// Unconnected outbound sockets (including sing-box UDP relay, QUIC, and DNS)
// bind ephemeral ports in state 07 and their replies match conntrack before
// nat/PREROUTING, so they must not tear down active hopping rules.
func busyUDPPorts() (map[int]bool, error) {
	busy := map[int]bool{}
	ephemeralLo, ephemeralHi := ephemeralPortRange()
	for _, file := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		f, err := os.Open(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		err = parseBusyUDPPorts(f, ephemeralLo, ephemeralHi, busy)
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return busy, nil
}

func availableHops(rules []agentclient.HopRule, busy map[int]bool) ([]agentclient.HopRule, error) {
	var active []agentclient.HopRule
	var conflict error
	for _, rule := range rules {
		used := false
		for p := rule.Start; p <= rule.End; p++ {
			if busy[p] {
				conflict = errors.Join(conflict, fmt.Errorf("节点 %d 的跳跃端口 UDP %d 已被占用", rule.NodeID, p))
				used = true
				break
			}
		}
		if !used {
			active = append(active, rule)
		}
	}
	return active, conflict
}

func hasNetAdmin() bool {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		// Fall back to probing netlink when capget itself is unavailable.
		return true
	}
	return data[0].Effective&(1<<uint(unix.CAP_NET_ADMIN)) != 0
}

func syncHops(ctx context.Context, id int64, cfg agentclient.HopConfig) agentclient.HopStatus {
	status := agentclient.HopStatus{Backend: cfg.Backend}
	if id < 1 {
		return status
	}
	rules := cfg.Rules
	var err error
	if cfg.Backend == "manual" {
		rules = nil
	}
	if len(rules) > 0 {
		busy, readErr := busyUDPPorts()
		if readErr != nil {
			err = readErr
			rules = nil
		} else {
			rules, err = availableHops(rules, busy)
		}
	}
	if len(rules) == 0 {
		// Without CAP_NET_ADMIN this process cannot have installed firewall
		// rules; avoid surfacing EPERM on servers with no managed HY2 rules
		// or explicitly running in manual mode.
		if hasNetAdmin() {
			err = errors.Join(err, clearUnusedHops(ctx, id, ""))
		}
	} else {
		var applyErr error
		status, applyErr = applyHopTables(ctx, id, cfg.Backend, rules)
		err = errors.Join(err, applyErr)
	}
	if err != nil {
		status.Error = err.Error()
	}
	return status
}

// Check whether the host has a NAT table before invoking xtables. In
// particular, a legacy list operation may itself create a table, changing
// the next auto-detection result.
func hasLegacyNAT(ipv6 bool) (bool, error) {
	file := "/proc/net/ip_tables_names"
	if ipv6 {
		file = "/proc/net/ip6_tables_names"
	}
	names, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return slices.Contains(strings.Fields(string(names)), "nat"), err
}

func nftUnavailable(err error) bool {
	return errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOENT)
}

func nftDenied(err error) bool {
	return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)
}

func clearUnusedHops(ctx context.Context, id int64, keep string) error {
	var err error
	if keep != "nftables" {
		if e := syncNFTables(id, nil); e != nil && !nftUnavailable(e) && !(keep == "" && nftDenied(e)) {
			err = e
		}
	}
	for _, ipv6 := range []bool{false, true} {
		if keep != "iptables-legacy" {
			present, e := hasLegacyNAT(ipv6)
			if present {
				bin := iptablesBinary(ctx, "iptables-legacy", ipv6)
				if _, lookErr := exec.LookPath(bin); lookErr == nil {
					e = syncIPTables(ctx, bin, id, nil)
				}
			}
			err = errors.Join(err, e)
		}
		if keep == "iptables-nft" {
			continue
		}
		family := nftables.TableFamilyIPv4
		if ipv6 {
			family = nftables.TableFamilyIPv6
		}
		c := &nftables.Conn{}
		chains, e := c.ListChainsOfTableFamily(family)
		if e != nil && !nftUnavailable(e) && !(keep == "" && nftDenied(e)) {
			err = errors.Join(err, e)
		}
		for _, ch := range chains {
			if ch.Table.Name == "nat" && ch.Name == hopChain(id) {
				bin := iptablesBinary(ctx, "iptables-nft", ipv6)
				err = errors.Join(err, syncIPTables(ctx, bin, id, nil))
				break
			}
		}
	}
	return err
}

// A default iptables-nft symlink may exist even on a legacy-only kernel.
func hopBackends(ctx context.Context, backend string, ipv6 bool) []string {
	if backend == "nftables" {
		return []string{"nftables"}
	}
	mode := iptablesMode(ctx)
	_, hasLegacy := exec.LookPath("iptables-legacy")
	if backend == "iptables" {
		if mode != "iptables-legacy" && hasLegacy == nil {
			return []string{mode, "iptables-legacy"}
		}
		return []string{mode}
	}
	if mode == "iptables-legacy" {
		legacy6, _ := hasLegacyNAT(true)
		if legacyActive() && (!ipv6 || legacy6) {
			return []string{mode, "nftables"}
		}
	} else if hasLegacy == nil {
		return []string{"nftables", mode, "iptables-legacy"}
	}
	return []string{"nftables", mode}
}

func tryHopBackend(ctx context.Context, id int64, mode string, rules []agentclient.HopRule, ipv6 bool) (agentclient.HopStatus, error) {
	status := agentclient.HopStatus{Backend: mode}
	if mode == "nftables" {
		if err := syncNFTables(id, rules); err != nil {
			return status, fmt.Errorf("nftables: %w", err)
		}
		status.IPv4, status.IPv6 = true, ipv6
		return status, nil
	}
	v4err := syncIPTables(ctx, iptablesBinary(ctx, mode, false), id, rules)
	status.IPv4 = v4err == nil
	var v6err error
	if ipv6 {
		v6err = syncIPTables(ctx, iptablesBinary(ctx, mode, true), id, rules)
		status.IPv6 = v6err == nil
	}
	return status, errors.Join(v4err, v6err)
}

func applyHopTables(ctx context.Context, id int64, backend string, rules []agentclient.HopRule) (agentclient.HopStatus, error) {
	_, v6Err := os.Stat("/proc/net/udp6")
	ipv6 := v6Err == nil
	status := agentclient.HopStatus{Backend: backend}
	var failure error
	keep := ""
	for _, mode := range hopBackends(ctx, backend, ipv6) {
		candidate, err := tryHopBackend(ctx, id, mode, rules, ipv6)
		if err == nil {
			status, keep, failure = candidate, mode, nil
			break
		}
		// Keep the first working family if no backend can provide both.
		if keep == "" && (candidate.IPv4 || candidate.IPv6) {
			status, keep = candidate, mode
		}
		failure = errors.Join(failure, err)
	}
	// A failed switch must still retire old redirects, including deleted nodes.
	if cleanupErr := clearUnusedHops(ctx, id, keep); cleanupErr != nil {
		status.IPv4 = false
		status.IPv6 = false
		return status, errors.Join(failure, cleanupErr)
	}
	if keep != "" {
		status.Rules = rules
	}
	return status, failure
}
