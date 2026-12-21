package agentruntime

import (
	"bytes"
	"fmt"
	"reflect"

	"github.com/sagernet/nftables"
	"github.com/sagernet/nftables/binaryutil"
	"github.com/sagernet/nftables/expr"
	"golang.org/x/sys/unix"

	"vps-node/internal/agentclient"
)

// Only redirect packets for this host, never transit traffic on a router.
func nftHopRule(chain *nftables.Chain, r agentclient.HopRule) *nftables.Rule {
	port := binaryutil.BigEndian.PutUint16
	return &nftables.Rule{Table: chain.Table, Chain: chain, UserData: []byte(fmt.Sprintf("vps-node:hy2:%d", r.NodeID)),
		Exprs: []expr.Any{
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_UDP}},
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
			&expr.Cmp{Op: expr.CmpOpGte, Register: 1, Data: port(uint16(r.Start))},
			&expr.Cmp{Op: expr.CmpOpLte, Register: 1, Data: port(uint16(r.End))},
			&expr.Fib{Register: 1, FlagDADDR: true, ResultADDRTYPE: true},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.NativeEndian.PutUint32(unix.RTN_LOCAL)},
			&expr.Immediate{Register: 1, Data: port(uint16(r.Port))},
			&expr.Redir{RegisterProtoMin: 1, Flags: unix.NF_NAT_RANGE_PROTO_SPECIFIED},
		}}
}

func syncNFTables(serverID int64, rules []agentclient.HopRule) error {
	c := &nftables.Conn{}
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: fmt.Sprintf("vps_node_hy2_%d", serverID)}
	chain := &nftables.Chain{Table: table, Name: "hy2_prerouting", Type: nftables.ChainTypeNAT, Hooknum: nftables.ChainHookPrerouting, Priority: nftables.ChainPriorityNATDest}
	tables, err := c.ListTablesOfFamily(table.Family)
	if err != nil {
		return err
	}
	exists := false
	for _, t := range tables {
		if t.Name == table.Name {
			exists = true
			break
		}
	}
	if !exists && len(rules) == 0 {
		return nil
	}
	if exists {
		chains, err := c.ListChainsOfTableFamily(table.Family)
		if err != nil {
			return err
		}
		equal := false
		for _, ch := range chains {
			if ch.Table.Name != table.Name {
				continue
			}
			if ch.Name != chain.Name || ch.Type != chain.Type || ch.Hooknum == nil || *ch.Hooknum != *chain.Hooknum || ch.Priority == nil || *ch.Priority != *chain.Priority {
				return fmt.Errorf("unexpected chain in %s", table.Name)
			}
			current, err := c.GetRules(table, chain)
			if err != nil {
				return err
			}
			equal = len(current) == len(rules) && len(rules) > 0
			for i, r := range current {
				if !bytes.HasPrefix(r.UserData, []byte("vps-node:hy2:")) {
					return fmt.Errorf("unmanaged rule in %s", table.Name)
				}
				if equal {
					want := nftHopRule(chain, rules[i])
					equal = bytes.Equal(r.UserData, want.UserData) && reflect.DeepEqual(r.Exprs, want.Exprs)
				}
			}
		}
		if equal {
			return nil
		}
		// The delete and recreation are committed together in one netlink batch.
		c.DelTable(table)
	}
	if len(rules) > 0 {
		c.AddTable(table)
		c.AddChain(chain)
		for _, r := range rules {
			c.AddRule(nftHopRule(chain, r))
		}
	}
	return c.Flush()
}
