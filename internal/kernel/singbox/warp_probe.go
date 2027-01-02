package singbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	singJSON "github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"
)

// DialEndpointContext dials addr through a named endpoint (e.g. "warp-7") on
// the currently running sing-box instance. ok is false when no instance is
// running or the tag is not registered, letting callers fall back to an
// ephemeral endpoint.
func (r *Runtime) DialEndpointContext(ctx context.Context, tag, network, addr string) (net.Conn, bool, error) {
	if r == nil || tag == "" {
		return nil, false, nil
	}
	r.mu.Lock()
	inst := r.inst
	r.mu.Unlock()
	if inst == nil {
		return nil, false, nil
	}
	ep, ok := inst.Outbound().Outbound(tag)
	if !ok {
		return nil, false, nil
	}
	conn, err := ep.DialContext(ctx, network, M.ParseSocksaddr(addr))
	return conn, true, err
}

// WarpProbeEndpoint holds the WireGuard parameters for an ephemeral one-shot
// WARP availability probe.
type WarpProbeEndpoint struct {
	Address       []string
	PrivateKey    string
	Reserved      []int
	PeerPublicKey string
	PeerAddress   string
	PeerPort      int
	MTU           int
}

// StartEphemeralWarpEndpoint spins up an in-process sing-box instance with
// only a single wireguard endpoint (no inbound listeners) and returns a dialer
// routed through it plus a cleanup function.
func StartEphemeralWarpEndpoint(ctx context.Context, cfg WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	peerAddress := strings.TrimSpace(cfg.PeerAddress)
	if peerAddress == "" {
		peerAddress = "engage.cloudflareclient.com"
	}
	peerPort := cfg.PeerPort
	if peerPort <= 0 {
		peerPort = 2408
	}
	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = 1280
	}
	peer := map[string]any{
		"address":     peerAddress,
		"port":        peerPort,
		"public_key":  cfg.PeerPublicKey,
		"allowed_ips": []string{"0.0.0.0/0", "::/0"},
	}
	if len(cfg.Reserved) > 0 {
		peer["reserved"] = cfg.Reserved
	}
	raw := map[string]any{
		"log": map[string]any{"disabled": true},
		"endpoints": []map[string]any{{
			"type":        "wireguard",
			"tag":         "warp-probe",
			"address":     cfg.Address,
			"private_key": cfg.PrivateKey,
			"peers":       []map[string]any{peer},
			"mtu":         mtu,
		}},
		"outbounds": []map[string]any{{"type": "direct", "tag": "direct"}},
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal warp probe config: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	boxCtx := include.Context(context.Background())
	opts, err := singJSON.UnmarshalExtendedContext[option.Options](boxCtx, body)
	if err != nil {
		return nil, nil, fmt.Errorf("parse warp probe config: %w", err)
	}
	inst, err := box.New(box.Options{Context: boxCtx, Options: opts})
	if err != nil {
		return nil, nil, fmt.Errorf("build warp probe instance: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = inst.Close()
		return nil, nil, err
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		return nil, nil, fmt.Errorf("start warp probe instance: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = inst.Close()
		return nil, nil, err
	}
	ep, ok := inst.Outbound().Outbound("warp-probe")
	if !ok {
		_ = inst.Close()
		return nil, nil, errors.New("warp probe endpoint not registered")
	}
	dial := func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		return ep.DialContext(dialCtx, network, M.ParseSocksaddr(addr))
	}
	var closeOnce sync.Once
	cleanup := func() {
		closeOnce.Do(func() {
			_ = inst.Close()
		})
	}
	return dial, cleanup, nil
}
