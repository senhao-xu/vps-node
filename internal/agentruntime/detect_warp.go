package agentruntime

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"vps-node/internal/agentclient"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

const (
	detectionTypeWarp   = "warp"
	defaultWarpTraceURL = "https://www.cloudflare.com/cdn-cgi/trace"
	warpProbeTimeout    = 15 * time.Second
	warpTraceMaxBytes   = 16 * 1024
)

type warpProbeParams struct {
	AccountID     int64    `json:"account_id"`
	Missing       bool     `json:"missing,omitempty"`
	EndpointTag   string   `json:"endpoint_tag,omitempty"`
	Address       []string `json:"address,omitempty"`
	PrivateKey    string   `json:"private_key,omitempty"`
	Reserved      []int    `json:"reserved,omitempty"`
	PeerPublicKey string   `json:"peer_public_key,omitempty"`
	PeerAddress   string   `json:"peer_address,omitempty"`
	PeerPort      int      `json:"peer_port,omitempty"`
	MTU           int      `json:"mtu,omitempty"`
}

// WarpDetector verifies that a WARP WireGuard tunnel can reach Cloudflare and
// actually exits through WARP (warp=on or warp=plus in /cdn-cgi/trace).
// When the account is already running on this agent's sing-box instance, the
// probe dials through that live endpoint directly so it tests real user egress
// without starting a competing WireGuard session with the same private key.
type WarpDetector struct {
	dialLive      func(ctx context.Context, tag, network, addr string) (net.Conn, bool, error)
	dialEphemeral func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error)
	traceURL      string
	insecureTLS   bool
}

func NewWarpDetector(runtime *kernelsingbox.Runtime) *WarpDetector {
	return &WarpDetector{
		dialLive:      runtime.DialEndpointContext,
		dialEphemeral: kernelsingbox.StartEphemeralWarpEndpoint,
		traceURL:      defaultWarpTraceURL,
	}
}

func (d *WarpDetector) Type() string { return detectionTypeWarp }

func (d *WarpDetector) Run(ctx context.Context, rawParams json.RawMessage) ([]agentclient.DetectionItem, error) {
	var params warpProbeParams
	if err := json.Unmarshal(rawParams, &params); err != nil || params.AccountID < 1 {
		return nil, fmt.Errorf("invalid warp probe params")
	}
	res := d.probe(ctx, params)
	buf, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return []agentclient.DetectionItem{buf}, nil
}

func (d *WarpDetector) probe(ctx context.Context, params warpProbeParams) agentclient.WarpResultItem {
	out := agentclient.WarpResultItem{
		AccountID: params.AccountID,
		Status:    "fail",
	}
	if params.Missing {
		out.Error = "warp account no longer exists"
		return out
	}

	probeCtx, cancel := context.WithTimeout(ctx, warpProbeTimeout)
	defer cancel()

	dialFn, cleanup, err := d.prepareDialer(probeCtx, params)
	if err != nil {
		out.Error = truncate(err.Error(), 256)
		return out
	}
	if cleanup != nil {
		defer cleanup()
	}

	transport := &http.Transport{
		DialContext:       dialFn,
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: d.insecureTLS},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   warpProbeTimeout,
	}

	traceURL := d.traceURL
	if traceURL == "" {
		traceURL = defaultWarpTraceURL
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, traceURL, nil)
	if err != nil {
		out.Error = truncate(err.Error(), 256)
		return out
	}
	req.Header.Set("User-Agent", "vps-node-warp-probe/1.0")

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	out.RTTMS = math.Round(float64(elapsed.Microseconds())/100.0) / 10.0
	if err != nil {
		out.Error = truncate(err.Error(), 256)
		return out
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, warpTraceMaxBytes))
	if err != nil {
		out.Error = truncate(err.Error(), 256)
		return out
	}
	if resp.StatusCode != http.StatusOK {
		out.Error = fmt.Sprintf("cloudflare trace returned HTTP %d", resp.StatusCode)
		return out
	}

	fields := parseCloudflareTrace(string(body))
	out.WarpMode = strings.ToLower(fields["warp"])
	out.ExitIP = fields["ip"]
	out.Loc = strings.ToUpper(fields["loc"])
	out.Colo = strings.ToUpper(fields["colo"])

	switch out.WarpMode {
	case "on", "plus":
		out.Status = "ok"
	case "off":
		out.Error = "tunnel reached Cloudflare without WARP egress (warp=off)"
	default:
		out.Error = "unexpected Cloudflare trace response (missing warp field)"
	}
	return out
}

func (d *WarpDetector) prepareDialer(ctx context.Context, params warpProbeParams) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
	var (
		mu       sync.Mutex
		ephDial  func(ctx context.Context, network, addr string) (net.Conn, error)
		ephClose func()
		closed   bool
		starting bool
		startCh  chan struct{}
	)

	startEphemeral := func(callCtx context.Context) (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
		for {
			mu.Lock()
			if closed {
				mu.Unlock()
				return nil, context.Canceled
			}
			if ephDial != nil {
				dial := ephDial
				mu.Unlock()
				return dial, nil
			}
			if starting {
				ch := startCh
				mu.Unlock()
				select {
				case <-ch:
					continue
				case <-callCtx.Done():
					return nil, callCtx.Err()
				}
			}
			if d.dialEphemeral == nil {
				mu.Unlock()
				return nil, fmt.Errorf("wireguard probe dialer unavailable")
			}
			if params.PrivateKey == "" || params.PeerPublicKey == "" || len(params.Address) == 0 {
				mu.Unlock()
				return nil, fmt.Errorf("warp account is missing required wireguard parameters")
			}
			if err := callCtx.Err(); err != nil {
				mu.Unlock()
				return nil, err
			}
			starting = true
			ch := make(chan struct{})
			startCh = ch
			mu.Unlock()

			dial, closeFn, err := d.dialEphemeral(callCtx, kernelsingbox.WarpProbeEndpoint{
				Address:       params.Address,
				PrivateKey:    params.PrivateKey,
				Reserved:      params.Reserved,
				PeerPublicKey: params.PeerPublicKey,
				PeerAddress:   params.PeerAddress,
				PeerPort:      params.PeerPort,
				MTU:           params.MTU,
			})

			mu.Lock()
			starting = false
			startCh = nil
			if err != nil {
				close(ch)
				mu.Unlock()
				return nil, err
			}
			if closed || callCtx.Err() != nil {
				wasClosed := closed
				close(ch)
				mu.Unlock()
				if closeFn != nil {
					closeFn()
				}
				if wasClosed {
					return nil, context.Canceled
				}
				return nil, callCtx.Err()
			}
			ephDial = dial
			ephClose = closeFn
			close(ch)
			mu.Unlock()
			return dial, nil
		}
	}

	cleanup := func() {
		mu.Lock()
		if closed {
			mu.Unlock()
			return
		}
		closed = true
		closeFn := ephClose
		ephClose = nil
		mu.Unlock()
		if closeFn != nil {
			closeFn()
		}
	}

	if params.EndpointTag == "" || d.dialLive == nil {
		dial, err := startEphemeral(ctx)
		if err != nil {
			return nil, nil, err
		}
		return dial, cleanup, nil
	}

	dial := func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		conn, ok, err := d.dialLive(dialCtx, params.EndpointTag, network, addr)
		if ok {
			return conn, err
		}
		fallback, err := startEphemeral(dialCtx)
		if err != nil {
			return nil, err
		}
		return fallback(dialCtx, network, addr)
	}
	return dial, cleanup, nil
}

func parseCloudflareTrace(body string) map[string]string {
	out := make(map[string]string, 12)
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}
