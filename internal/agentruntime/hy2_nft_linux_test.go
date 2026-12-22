package agentruntime

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/nftables"
	"golang.org/x/sys/unix"

	"vps-node/internal/agentclient"
)

// Run in a disposable network namespace only. The ordinary suite never
// writes to the machine's firewall.
func requireHopNamespace(t *testing.T) {
	if os.Getenv("HY2_TEST_NETNS") != "1" {
		t.Skip("requires an isolated network namespace")
	}
	if a, _ := os.Readlink("/proc/self/ns/net"); a == "" {
		t.Fatal("missing network namespace")
	} else if b, _ := os.Readlink("/proc/1/ns/net"); a == b {
		t.Fatal("must use a private network namespace")
	}
}

func TestHY2NativeNamespace(t *testing.T) {
	requireHopNamespace(t)
	const serverID = 789
	rules := []agentclient.HopRule{{NodeID: 1, Start: 21000, End: 21999, Port: 1443}, {NodeID: 2, Start: 31000, End: 31999, Port: 2443}}
	c := &nftables.Conn{}
	table := &nftables.Table{Name: "vps_node_hy2_789", Family: nftables.TableFamilyINet}
	chain := &nftables.Chain{Name: "hy2_prerouting", Table: table}
	apply := func() uint64 {
		t.Helper()
		if err := syncNFTables(serverID, rules); err != nil {
			t.Fatal(err)
		}
		got, err := c.GetRules(table, chain)
		if err != nil || len(got) != len(rules) {
			t.Fatalf("got %d rules, err=%v", len(got), err)
		}
		if len(got) == 0 {
			return 0
		}
		return got[0].Handle
	}
	pid := hopPeer(t)
	first := apply()
	testRedirect(t, pid, "192.0.2.1", 21000, 1443)
	testRedirect(t, pid, "2001:db8::1", 21999, 1443)
	if apply() != first {
		t.Fatal("unchanged config was rewritten")
	}
	foreign := c.AddChain(&nftables.Chain{Table: table, Name: "foreign"})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := syncNFTables(serverID, rules); err == nil {
		t.Fatal("unexpected chain ignored")
	}
	c.DelChain(foreign)
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	rules = rules[:1]
	rules[0].Port = 6443
	apply()
	c.FlushChain(chain)
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	apply()
	if err := syncNFTables(serverID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListTableOfFamily(table.Name, table.Family); err == nil {
		t.Fatal("table survived cleanup")
	}
}

func TestHY2BusyPortNamespace(t *testing.T) {
	requireHopNamespace(t)
	pid := hopPeer(t)
	t.Cleanup(func() {
		if err := syncNFTables(789, nil); err != nil {
			t.Error(err)
		}
	})
	conflict := agentclient.HopRule{NodeID: 1, Start: 51800, End: 51900, Port: 1443}
	other := agentclient.HopRule{NodeID: 2, Start: 22000, End: 22010, Port: 2443}
	cfg := agentclient.HopConfig{Backend: "nftables", Rules: []agentclient.HopRule{conflict, other}}
	if status := syncHops(t.Context(), 789, cfg); len(status.Rules) != 2 || status.Error != "" {
		t.Fatal(status)
	}

	// A fixed service starts inside a range that was already forwarded.
	service, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 51820})
	if err != nil {
		t.Fatal(err)
	}
	status := syncHops(t.Context(), 789, cfg)
	service.Close()
	if !strings.Contains(status.Error, "51820") || len(status.Rules) != 1 || status.Rules[0] != other {
		t.Fatalf("expected only the conflicting redirect to be retired: %+v", status)
	}
	testRedirect(t, pid, "192.0.2.1", 51820, 51820)
	testRedirect(t, pid, "192.0.2.1", 22000, 2443)
}

func TestHY2IPTablesNamespace(t *testing.T) {
	requireHopNamespace(t)
	mode := os.Getenv("HY2_TEST_IPTABLES")
	if mode != "iptables-nft" && mode != "iptables-legacy" {
		t.Skip("set HY2_TEST_IPTABLES to the flavor to test")
	}
	pid := hopPeer(t)
	for _, ipv6 := range []bool{false, true} {
		bin := iptablesBinary(t.Context(), mode, ipv6)
		if ipv6 && mode == "iptables-legacy" {
			if _, err := xtables(t.Context(), bin, "", "-t", "nat", "-S"); err != nil {
				t.Logf("IPv6 legacy NAT unavailable: %v", err)
				continue
			}
		}
		rules := []agentclient.HopRule{{NodeID: 1, Start: 21000, End: 21999, Port: 1443}, {NodeID: 2, Start: 31000, End: 31999, Port: 2443}}
		apply := func(rules []agentclient.HopRule) {
			t.Helper()
			if err := syncIPTables(t.Context(), bin, 789, rules); err != nil {
				out, _ := xtables(t.Context(), bin, "", "-t", "nat", "-S")
				t.Fatalf("%v: %s", err, out)
			}
		}
		// Listing the host NAT table also requires extensions for unrelated rules.
		other := []string{"PREROUTING", "-p", "tcp", "--dport", "8000", "-j", "REDIRECT", "--to-ports", "8001"}
		if _, err := xtables(t.Context(), bin, "", append([]string{"-t", "nat", "-A"}, other...)...); err != nil {
			t.Fatal(err)
		}
		apply(rules)
		apply(rules)
		ip := "192.0.2.1"
		if ipv6 {
			ip = "2001:db8::1"
		}
		testRedirect(t, pid, ip, 21000, 1443)
		rules[0].Port = 5443
		apply(rules[:1])
		testRedirect(t, pid, ip, 21999, 5443)
		apply(nil)
		apply(nil)
		if _, err := xtables(t.Context(), bin, "", append([]string{"-t", "nat", "-C"}, other...)...); err != nil {
			t.Fatalf("unrelated TCP rule lost: %v", err)
		}
	}
}

func TestHY2SwitchNamespace(t *testing.T) {
	requireHopNamespace(t)
	pid := hopPeer(t)
	cfg := agentclient.HopConfig{Backend: "iptables", Rules: []agentclient.HopRule{{NodeID: 3, Start: 22000, End: 22010, Port: 2443}}}
	for _, backend := range []string{"iptables", "nftables", "auto", "manual"} {
		cfg.Backend = backend
		status := syncHops(t.Context(), 789, cfg)
		t.Logf("%s: %+v", backend, status)
		if backend == "manual" {
			if len(status.Rules) != 0 || status.Error != "" {
				t.Fatal(status)
			}
			break
		}
		if !status.IPv4 || len(status.Rules) != 1 {
			t.Fatal(status)
		}
		testRedirect(t, pid, "192.0.2.1", 22000, 2443)
		if backend != "iptables" && !status.IPv6 {
			t.Fatal(status)
		}
		if status.IPv6 {
			testRedirect(t, pid, "2001:db8::1", 22010, 2443)
		}
	}
}

func TestHY2FailedSwitchNamespace(t *testing.T) {
	requireHopNamespace(t)
	ctx := t.Context()
	const id = 790
	cfg := agentclient.HopConfig{Backend: "iptables", Rules: []agentclient.HopRule{{NodeID: 3, Start: 22000, End: 22010, Port: 2443}}}
	status := syncHops(ctx, id, cfg)
	if !status.IPv4 {
		t.Fatal(status)
	}
	c := &nftables.Conn{}
	table := c.AddTable(&nftables.Table{Name: "vps_node_hy2_790", Family: nftables.TableFamilyINet})
	c.AddChain(&nftables.Chain{Name: "foreign", Table: table})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	cfg.Backend = "nftables"
	if failed := syncHops(ctx, id, cfg); failed.Error == "" || len(failed.Rules) != 0 {
		t.Fatal(failed)
	}
	if _, err := c.ListChain(table, "foreign"); err != nil {
		t.Fatal(err)
	}
	bin := iptablesBinary(ctx, status.Backend, false)
	out, err := xtables(ctx, bin, "", "-t", "nat", "-S")
	if err != nil || strings.Contains(out, hopChain(id)) {
		t.Fatalf("old redirect survived failed switch: %v %s", err, out)
	}
}

func hopPeer(t *testing.T) string {
	t.Helper()
	peer := exec.Command("unshare", "--net", "sh", "-c", "echo ready && exec sleep 30")
	ready, err := peer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Process.Kill(); peer.Wait() })
	if _, err := ready.Read(make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(peer.Process.Pid)
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", "hy2test").Run() })
	run("ip", "link", "add", "hy2test", "type", "veth", "peer", "name", "client", "netns", pid)
	run("ip", "link", "set", "hy2test", "up")
	run("ip", "addr", "add", "192.0.2.1/24", "dev", "hy2test")
	run("ip", "addr", "add", "2001:db8::1/64", "dev", "hy2test", "nodad")
	run("nsenter", "-t", pid, "-n", "ip", "link", "set", "client", "up")
	run("nsenter", "-t", pid, "-n", "ip", "addr", "add", "192.0.2.2/24", "dev", "client")
	run("nsenter", "-t", pid, "-n", "ip", "addr", "add", "2001:db8::2/64", "dev", "client", "nodad")
	return pid
}

func testRedirect(t *testing.T, pid, ip string, in, out int) {
	t.Helper()
	addr := net.ParseIP(ip)
	listener, err := net.ListenUDP("udp", &net.UDPAddr{IP: addr, Port: out})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	send := `import socket,sys
ip=sys.argv[1]
s=socket.socket(socket.AF_INET6 if ":" in ip else socket.AF_INET,socket.SOCK_DGRAM)
s.sendto(b"test",(ip,int(sys.argv[2])))`
	if result, err := exec.Command("nsenter", "-t", pid, "-n", "python3", "-c", send, ip, strconv.Itoa(in)).CombinedOutput(); err != nil {
		t.Fatalf("send: %v %s", err, result)
	}
	listener.SetDeadline(time.Now().Add(2 * time.Second))
	data := make([]byte, 16)
	n, _, err := listener.ReadFromUDP(data)
	if err != nil || string(data[:n]) != "test" {
		t.Fatalf("redirect %s:%d -> %d: %v", ip, in, out, err)
	}
}

func TestHY2BoundUDPPortsDistinguishesAutomaticAndExplicitBinds(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			auto, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host)})
			if err != nil {
				t.Skipf("loopback UDP unavailable: %v", err)
			}
			addr := auto.LocalAddr().(*net.UDPAddr)
			ports, err := boundUDPPorts()
			auto.Close()
			if errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EAFNOSUPPORT) ||
				errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				t.Skipf("UDP diagnostics unavailable: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if ports[addr.Port] {
				t.Fatalf("automatically bound UDP port %d marked busy", addr.Port)
			}
			fixed, err := net.ListenUDP("udp", addr)
			if err != nil {
				t.Fatalf("rebind %s: %v", addr, err)
			}
			defer fixed.Close()
			ports, err = boundUDPPorts()
			if err != nil || !ports[addr.Port] {
				t.Fatalf("explicit listener on %s missed: %v", addr, err)
			}
		})
	}
}

func TestHY2ProcFallbackProtectsHighPortsAndSkipsConnected(t *testing.T) {
	sample := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops",
		"   0: 00000000:4E20 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 1 2 00000000 0",
		"   1: 00000000:CA6C 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 2 2 00000000 0",
		"   2: 0100007F:2710 08080808:0035 01 00000000:00000000 00:00000000 00000000     0        0 3 2 00000000 0",
	}, "\n")
	busy := map[int]bool{}
	if err := parseBusyUDPPorts(strings.NewReader(sample), busy); err != nil {
		t.Fatal(err)
	}
	if !busy[20000] {
		t.Fatal("non-ephemeral listening UDP port 20000 should be busy")
	}
	rule := agentclient.HopRule{NodeID: 9, Start: 51800, End: 51900, Port: 443}
	if active, err := availableHops([]agentclient.HopRule{rule}, busy); err == nil || len(active) > 0 {
		t.Fatal("range containing the UDP listener on port 51820 must be rejected")
	}
	if busy[10000] {
		t.Fatal("connected UDP port 10000 must not be marked busy")
	}
}
