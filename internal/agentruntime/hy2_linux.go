package agentruntime

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mdlayher/netlink"
	"github.com/sagernet/nftables"
	"golang.org/x/sys/unix"

	"vps-node/internal/agentclient"
)

// INET_DIAG_BC_AUTO checks how a port was bound, even when a fixed
// listener and auto-assigned UDP relay sockets share the same port range.
func boundUDPPorts() (map[int]bool, error) {
	conn, err := netlink.Dial(unix.NETLINK_SOCK_DIAG, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return nil, err
	}

	// linux/inet_diag.h: an explicitly bound port skips the JMP and lands
	// exactly at the end (accept). An automatic bind jumps past it (reject).
	const (
		inetDiagReqV2Size   = 56
		inetDiagReqBytecode = 1
		inetDiagBCAuto      = 6
		inetDiagBCJump      = 1
	)
	filter := []byte{inetDiagBCAuto, 4, 0, 0, inetDiagBCJump, 4, 0, 0}
	binary.NativeEndian.PutUint16(filter[2:4], 8)
	binary.NativeEndian.PutUint16(filter[6:8], 8)
	attrs, err := netlink.MarshalAttributes([]netlink.Attribute{{Type: inetDiagReqBytecode, Data: filter}})
	if err != nil {
		return nil, err
	}
	req := make([]byte, inetDiagReqV2Size)
	req[1] = unix.IPPROTO_UDP
	binary.NativeEndian.PutUint32(req[4:8], 1<<unix.BPF_TCP_CLOSE) // unconnected UDP
	req = append(req, attrs...)
	busy := make(map[int]bool)
	for _, family := range []byte{unix.AF_INET, unix.AF_INET6} {
		req[0] = family
		messages, err := conn.Execute(netlink.Message{
			Header: netlink.Header{Type: unix.SOCK_DIAG_BY_FAMILY, Flags: netlink.Request | netlink.Dump},
			Data:   req,
		})
		if err != nil {
			if family == unix.AF_INET6 && (errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.ENOENT)) {
				continue
			}
			return nil, err
		}
		for _, msg := range messages {
			if len(msg.Data) < 6 || msg.Header.Flags&netlink.DumpInterrupted != 0 {
				return nil, errors.New("incomplete UDP socket dump")
			}
			port := binary.BigEndian.Uint16(msg.Data[4:6]) // inet_diag_msg.id.idiag_sport
			busy[int(port)] = true
		}
	}
	return busy, nil
}

func parseBusyUDPPorts(r io.Reader, busy map[int]bool) error {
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
			busy[int(port)] = true
		}
	}
	return scanner.Err()
}

func busyUDPPorts() (map[int]bool, error) {
	if ports, err := boundUDPPorts(); err == nil {
		return ports, nil
	}
	// Without UDP diagnostics, /proc cannot distinguish explicit binds from
	// automatic ones. Protect listeners even inside ip_local_port_range.
	busy := map[int]bool{}
	for _, file := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		f, err := os.Open(file)
		if file == "/proc/net/udp6" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		err = parseBusyUDPPorts(f, busy)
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
	return legacyNATPresent(ipv6, os.ReadFile, os.Stat, exec.LookPath)
}

func legacyNATPresent(ipv6 bool, readFile func(string) ([]byte, error), stat func(string) (os.FileInfo, error), lookPath func(string) (string, error)) (bool, error) {
	file := "/proc/net/ip_tables_names"
	baseMod := "ip_tables"
	natMod := "iptable_nat"
	legacyBin := "iptables-legacy"
	if ipv6 {
		file = "/proc/net/ip6_tables_names"
		baseMod = "ip6_tables"
		natMod = "ip6table_nat"
		legacyBin = "ip6tables-legacy"
	}
	names, err := readFile(file)
	if err == nil {
		return slices.Contains(strings.Fields(string(names)), "nat"), nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if !errors.Is(err, os.ErrPermission) {
		return false, err
	}
	// Linux creates /proc/net/ip{,6}_tables_names with 0440 root:root, so an
	// unprivileged systemd service with CAP_NET_ADMIN receives EACCES whenever
	// ip_tables is loaded. Inspect /sys/module and /proc/modules (0444) to
	// detect whether the legacy NAT table module is actually loaded without
	// triggering kernel auto-loading.
	if _, statErr := stat("/sys/module/" + natMod); statErr == nil {
		return true, nil
	}
	if mods, modErr := readFile("/proc/modules"); modErr == nil {
		hasBase, hasNAT := false, false
		for line := range strings.Lines(string(mods)) {
			name, _, ok := strings.Cut(line, " ")
			if !ok {
				continue
			}
			if name == natMod {
				hasNAT = true
				break
			}
			if name == baseMod {
				hasBase = true
			}
		}
		if hasNAT {
			return true, nil
		}
		// Modular kernel with ip_tables loaded but iptable_nat absent.
		if hasBase {
			return false, nil
		}
	}
	// Monolithic kernel or unreadable /proc/modules: only attempt legacy cleanup
	// when the legacy helper binary is installed.
	if _, lookErr := lookPath(legacyBin); lookErr == nil {
		return true, nil
	}
	return false, nil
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
				e = syncIPTables(ctx, bin, id, nil)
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
	// A partial iptables update keeps this backend. Its failed family may
	// still redirect the previous revision's ports after a failed restore.
	if keep != "" && ipv6 && status.IPv4 != status.IPv6 {
		bin := iptablesBinary(ctx, keep, !status.IPv6)
		failure = errors.Join(failure, syncIPTables(ctx, bin, id, nil))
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
