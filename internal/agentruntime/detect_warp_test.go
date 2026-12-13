package agentruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
		dialEphemeral: func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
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
		dialEphemeral: func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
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
		dialEphemeral: func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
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

func TestWarpDetectorConcurrentFallbackStartsOnceAndNoLeakOnCleanup(t *testing.T) {
	// 1. Concurrent dialFn calls falling back to ephemeral must start only once
	// and close exactly once on cleanup.
	var startCalls atomic.Int32
	var closeCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	d := &WarpDetector{
		dialLive: func(ctx context.Context, tag, network, addr string) (net.Conn, bool, error) {
			return nil, false, nil
		},
		dialEphemeral: func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
			if startCalls.Add(1) == 1 {
				close(started)
				<-release
			}
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			}
			return dial, func() { closeCalls.Add(1) }, nil
		},
	}

	params := warpProbeParams{
		AccountID:     1,
		EndpointTag:   "warp-1",
		Address:       []string{"172.16.0.2/32"},
		PrivateKey:    "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
		PeerPublicKey: "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wSf1sQ=",
	}
	dialFn, cleanup, err := d.prepareDialer(context.Background(), params)
	if err != nil {
		t.Fatalf("prepareDialer: %v", err)
	}

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := dialFn(context.Background(), "tcp", "example.com:443")
			if err != nil {
				errs <- err
				return
			}
			_ = conn.Close()
		}()
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent dial failed: %v", err)
	}
	cleanup()
	cleanup() // idempotent

	if startCalls.Load() != 1 {
		t.Fatalf("expected 1 ephemeral start across %d concurrent dials, got %d", workers, startCalls.Load())
	}
	if closeCalls.Load() != 1 {
		t.Fatalf("expected 1 ephemeral close, got %d", closeCalls.Load())
	}

	// 2. If cleanup() runs while dialEphemeral is still in flight, the returned
	// instance must be closed immediately and dial must fail with context.Canceled.
	var leakClose atomic.Int32
	inFlight := make(chan struct{})
	finishStart := make(chan struct{})
	d2 := &WarpDetector{
		dialLive: func(ctx context.Context, tag, network, addr string) (net.Conn, bool, error) {
			return nil, false, nil
		},
		dialEphemeral: func(ctx context.Context, cfg kernelsingbox.WarpProbeEndpoint) (func(ctx context.Context, network, addr string) (net.Conn, error), func(), error) {
			close(inFlight)
			<-finishStart
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				return nil, errors.New("should not be dialed after cleanup")
			}
			return dial, func() { leakClose.Add(1) }, nil
		},
	}
	dialFn2, cleanup2, err := d2.prepareDialer(context.Background(), params)
	if err != nil {
		t.Fatalf("prepareDialer 2: %v", err)
	}
	dialErrCh := make(chan error, 1)
	go func() {
		_, err := dialFn2(context.Background(), "tcp", "example.com:443")
		dialErrCh <- err
	}()
	<-inFlight
	cleanup2()
	close(finishStart)

	if err := <-dialErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("dial after concurrent cleanup must return context.Canceled, got %v", err)
	}
	if leakClose.Load() != 1 {
		t.Fatalf("in-flight ephemeral instance must be closed immediately on cleanup, got %d closes", leakClose.Load())
	}
}
