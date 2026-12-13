package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"vps-node/internal/agentclient"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

func TestWarpDetectorLiveAndFallback(t *testing.T) {
	traceServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fl=29f12\nh=www.cloudflare.com\nip=104.28.1.2\nts=1734000000\nwarp=plus\nloc=JP\ncolo=NRT\n"))
	}))
	defer traceServer.Close()

	liveCalls := &atomic.Int32{}
	ephCalls := &atomic.Int32{}
	ephClosed := &atomic.Int32{}

	d := &WarpDetector{
		traceURL:    traceServer.URL,
		insecureTLS: true,
		dialLive: func(ctx context.Context, tag, network, addr string) (net.Conn, bool, error) {
			if tag == "warp-7" {
				liveCalls.Add(1)
				conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				return conn, true, err
			}
			return nil, false, nil
		},
		dialEphemeral: func(cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
			ephCalls.Add(1)
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}
			return dial, func() { ephClosed.Add(1) }, nil
		},
	}

	// 1. Live endpoint tag present -> uses live runtime endpoint, never ephemeral.
	raw, _ := json.Marshal(warpProbeParams{
		AccountID:   11,
		EndpointTag: "warp-7",
	})
	items, err := d.Run(context.Background(), raw)
	if err != nil || len(items) != 1 {
		t.Fatalf("live probe failed: err=%v items=%d", err, len(items))
	}
	var got agentclient.WarpResultItem
	if err := json.Unmarshal(items[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "ok" || got.WarpMode != "plus" || got.ExitIP != "104.28.1.2" || got.Loc != "JP" || got.Colo != "NRT" {
		t.Fatalf("unexpected live probe result: %+v", got)
	}
	if liveCalls.Load() != 1 || ephCalls.Load() != 0 {
		t.Fatalf("expected live=1 eph=0, got live=%d eph=%d", liveCalls.Load(), ephCalls.Load())
	}

	// 2. Endpoint tag not on live runtime -> falls back to ephemeral and closes it.
	rawFallback, _ := json.Marshal(warpProbeParams{
		AccountID:     12,
		EndpointTag:   "warp-999",
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
		PeerAddress:   "engage.cloudflareclient.com",
		PeerPort:      2408,
	})
	items, err = d.Run(context.Background(), rawFallback)
	if err != nil || len(items) != 1 {
		t.Fatalf("fallback probe failed: err=%v items=%d", err, len(items))
	}
	if err := json.Unmarshal(items[0], &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "ok" || got.AccountID != 12 {
		t.Fatalf("unexpected fallback result: %+v", got)
	}
	if ephCalls.Load() != 1 || ephClosed.Load() != 1 {
		t.Fatalf("expected ephemeral dial+close once, got dial=%d close=%d", ephCalls.Load(), ephClosed.Load())
	}
}

func TestWarpDetectorFailureCases(t *testing.T) {
	warpOffServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ip=203.0.113.5\nwarp=off\nloc=US\ncolo=SJC\n"))
	}))
	defer warpOffServer.Close()

	d := &WarpDetector{
		traceURL:    warpOffServer.URL,
		insecureTLS: true,
		dialEphemeral: func(cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
			return func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}, func() {}, nil
		},
	}

	raw, _ := json.Marshal(warpProbeParams{
		AccountID:     5,
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	})
	items, err := d.Run(context.Background(), raw)
	if err != nil || len(items) != 1 {
		t.Fatalf("warp=off must return structured fail item, got err=%v", err)
	}
	var got agentclient.WarpResultItem
	_ = json.Unmarshal(items[0], &got)
	if got.Status != "fail" || got.WarpMode != "off" || !strings.Contains(got.Error, "warp=off") {
		t.Fatalf("unexpected warp=off item: %+v", got)
	}

	// Dial failure
	dFail := &WarpDetector{
		traceURL: warpOffServer.URL,
		dialEphemeral: func(cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
			return nil, nil, errors.New("udp 2408 unreachable")
		},
	}
	items, err = dFail.Run(context.Background(), raw)
	if err != nil || len(items) != 1 {
		t.Fatalf("dial failure must return structured fail item, got err=%v", err)
	}
	_ = json.Unmarshal(items[0], &got)
	if got.Status != "fail" || !strings.Contains(got.Error, "udp 2408 unreachable") {
		t.Fatalf("unexpected dial failure item: %+v", got)
	}

	// Missing account
	rawMissing, _ := json.Marshal(warpProbeParams{AccountID: 99, Missing: true})
	items, err = d.Run(context.Background(), rawMissing)
	if err != nil || len(items) != 1 {
		t.Fatalf("missing account must return fail item: %v", err)
	}
	_ = json.Unmarshal(items[0], &got)
	if got.Status != "fail" || !strings.Contains(got.Error, "no longer exists") {
		t.Fatalf("unexpected missing item: %+v", got)
	}
}
