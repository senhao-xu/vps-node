package web_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/db"
	"vps-node/internal/repo"
	"vps-node/internal/web"
)

func newTestEnvWithEventsMaxClients(t *testing.T, maxClients int) *testEnv {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("app key: %v", err)
	}
	handler, err := web.New(web.Options{
		DB:               d.DB,
		Repo:             repo.New(d.DB),
		Sessions:         adminauth.NewSessions(d.DB, time.Hour, false),
		Limiter:          adminauth.NewLimiter(3, time.Minute, time.Minute),
		AppKey:           key,
		Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		AdminUsername:    testAdminUser,
		AdminPassword:    testAdminPass,
		EventsMaxClients: maxClients,
	})
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return &testEnv{ts: ts, repo: repo.New(d.DB), db: d, appKey: key}
}

type sseEvent struct {
	name string
	data string
}

type sseStream struct {
	resp   *http.Response
	client *http.Client
	events chan sseEvent
	failed chan error
}

func openSSE(t *testing.T, e *testEnv, cookie *http.Cookie) *sseStream {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.AddCookie(cookie)
	client := e.ts.Client()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("open events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("expected 200 event stream, got %d body %s", resp.StatusCode, string(raw))
	}
	return newSSEStream(t, client, resp)
}

func newSSEStream(t *testing.T, client *http.Client, resp *http.Response) *sseStream {
	t.Helper()
	stream := &sseStream{
		resp:   resp,
		client: client,
		events: make(chan sseEvent, 16),
		failed: make(chan error, 1),
	}
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		current := sseEvent{}
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				current.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				current.data = strings.TrimPrefix(line, "data: ")
			case line == "":
				if current.name == "" && current.data == "" {
					continue
				}
				stream.events <- current
				current = sseEvent{}
			}
		}
		if err := scanner.Err(); err != nil {
			stream.failed <- err
			return
		}
		stream.failed <- io.EOF
	}()
	t.Cleanup(stream.close)
	return stream
}

func (s *sseStream) close() {
	s.resp.Body.Close()
	if tr, ok := s.client.Transport.(interface{ CloseIdleConnections() }); ok {
		tr.CloseIdleConnections()
	}
}

func (s *sseStream) next(t *testing.T, timeout time.Duration) sseEvent {
	t.Helper()
	select {
	case ev := <-s.events:
		return ev
	case err := <-s.failed:
		t.Fatalf("stream ended: %v", err)
	case <-time.After(timeout):
		t.Fatalf("no event within %s", timeout)
	}
	return sseEvent{}
}

func (s *sseStream) nextIfAvailable(t *testing.T, wait time.Duration) (sseEvent, bool) {
	t.Helper()
	select {
	case ev := <-s.events:
		return ev, true
	case err := <-s.failed:
		t.Fatalf("stream ended: %v", err)
	case <-time.After(wait):
		return sseEvent{}, false
	}
	return sseEvent{}, false
}

func decodeSnapshot(t *testing.T, ev sseEvent) map[string]any {
	t.Helper()
	if ev.name != "snapshot" {
		t.Fatalf("expected snapshot event, got %q data %q", ev.name, ev.data)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(ev.data), &payload); err != nil {
		t.Fatalf("decode snapshot %q: %v", ev.data, err)
	}
	return payload
}

func TestEventsRequiresAdminSession(t *testing.T) {
	e := newTestEnv(t)
	resp, body := e.do(t, http.MethodGet, "/api/events", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || errorCode(t, body) != "unauthorized" {
		t.Fatalf("events without admin session must be 401 unauthorized, got %d %s", resp.StatusCode, body)
	}
}

func TestEventsInitialSnapshotMatchesDashboard(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	e.seedServer(t, "s1")
	e.seedUser(t, "u1")

	stream := openSSE(t, e, cookie)
	payload := decodeSnapshot(t, stream.next(t, 5*time.Second))

	resp, body := e.do(t, http.MethodGet, "/api/dashboard", nil, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard: %d %s", resp.StatusCode, body)
	}
	if !reflect.DeepEqual(jsonMap(t, body), payload) {
		t.Fatalf("snapshot %v diverges from dashboard %s", payload, body)
	}
}

func TestEventsRejectsClientsBeyondCap(t *testing.T) {
	e := newTestEnvWithEventsMaxClients(t, 1)
	cookie := e.login(t)

	first := openSSE(t, e, cookie)
	first.next(t, 5*time.Second)

	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.AddCookie(cookie)
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("second connect: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || errorCode(t, string(raw)) != "unavailable" {
		t.Fatalf("stream beyond cap must be 503 unavailable, got %d %s", resp.StatusCode, string(raw))
	}

	first.close()
	// Closing the response body only tears down the client side; the server
	// handler is still parked in its select loop and releases the slot once it
	// observes the canceled request context. Retry until the slot frees up
	// instead of assuming the release is immediate.
	third := openSSEWithRetry(t, e, cookie, 5*time.Second)
	third.next(t, 5*time.Second)
}

// openSSEWithRetry keeps dialing /api/events until the broker admits the
// stream or the deadline passes. A 503 means the slot is still occupied by a
// previous client the server has not finished releasing yet.
func openSSEWithRetry(t *testing.T, e *testEnv, cookie *http.Cookie, timeout time.Duration) *sseStream {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		stream, ok := tryOpenSSE(t, e, cookie)
		if ok {
			return stream
		}
		if time.Now().After(deadline) {
			t.Fatalf("event stream slot was not released within %s", timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// tryOpenSSE returns ok=false when the server rejects the stream with 503,
// which the caller treats as a transient condition rather than a failure.
func tryOpenSSE(t *testing.T, e *testEnv, cookie *http.Cookie) (*sseStream, bool) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.AddCookie(cookie)
	client := e.ts.Client()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("open events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusServiceUnavailable {
			return nil, false
		}
		t.Fatalf("expected 200 event stream, got %d body %s", resp.StatusCode, string(raw))
	}
	return newSSEStream(t, client, resp), true
}

func TestEventsHeartbeatTransitionPushesImmediateSnapshot(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	serverID := e.seedServer(t, "s1")
	key := e.agentKey(t, cookie, serverID)

	stream := openSSE(t, e, cookie)
	initial := decodeSnapshot(t, stream.next(t, 5*time.Second))
	if initial["servers_online"] != float64(0) {
		t.Fatalf("seeded server without heartbeat must be offline, got %v", initial)
	}

	resp, body := e.doAgent(t, http.MethodPost, "/api/agent/heartbeat", validHB(), key)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", resp.StatusCode, body)
	}

	online := decodeSnapshot(t, stream.next(t, 5*time.Second))
	if online["servers_online"] != float64(1) {
		t.Fatalf("heartbeat transition must push updated snapshot, got %v", online)
	}

	resp, body = e.doAgent(t, http.MethodPost, "/api/agent/heartbeat", validHB(), key)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second heartbeat: %d %s", resp.StatusCode, body)
	}
	if extra, available := stream.nextIfAvailable(t, 1500*time.Millisecond); available {
		t.Fatalf("heartbeat without status transition must not push, got %v", extra)
	}
}

func TestEventsDisconnectDeregistersWithoutGoroutineLeak(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)

	before := runtime.NumGoroutine()
	stream := openSSE(t, e, cookie)
	stream.next(t, 5*time.Second)
	stream.close()

	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines did not settle after disconnect: before %d now %d", before, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEventsSnapshotPayloadHasNoSecrets(t *testing.T) {
	e := newTestEnv(t)
	cookie := e.login(t)
	e.seedServer(t, "s1")

	stream := openSSE(t, e, cookie)
	ev := stream.next(t, 5*time.Second)
	assertNoSecrets(t, fmt.Sprintf("%s %s", ev.name, ev.data))
}

func TestEventsLogoutImmediatelyTerminatesRevokedSession(t *testing.T) {
	e := newTestEnv(t)
	cookie1 := e.login(t)
	cookie2 := e.login(t)

	stream1 := openSSE(t, e, cookie1)
	stream2 := openSSE(t, e, cookie2)
	stream1.next(t, 5*time.Second)
	stream2.next(t, 5*time.Second)

	resp, body := e.do(t, http.MethodPost, "/api/admin/logout", nil, cookie1)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout: %d %s", resp.StatusCode, body)
	}

	// Revoked session's stream must terminate immediately.
	select {
	case <-stream1.failed:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream for logged-out session did not close promptly")
	}

	// Independent session's stream must remain open.
	select {
	case err := <-stream2.failed:
		t.Fatalf("other admin session SSE stream closed unexpectedly: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestEventsPeriodicRevalidationClosesRevokedDBSession(t *testing.T) {
	e := newTestEnvWithOptions(t, func(o *web.Options) {
		o.EventsTickInterval = 50 * time.Millisecond
	})
	cookie := e.login(t)

	stream := openSSE(t, e, cookie)
	stream.next(t, 5*time.Second)

	// Revoke session directly in DB (simulating expiration or out-of-band cleanup).
	if _, err := e.db.Exec(`DELETE FROM admin_sessions`); err != nil {
		t.Fatalf("delete sessions: %v", err)
	}

	select {
	case <-stream.failed:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not close after DB session invalidation")
	}
}

func TestEventsShutdownCtxTerminatesActiveStreamImmediately(t *testing.T) {
	shutdownCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	e := newTestEnvWithOptions(t, func(o *web.Options) {
		o.ShutdownCtx = shutdownCtx
	})
	cookie := e.login(t)

	stream := openSSE(t, e, cookie)
	stream.next(t, 5*time.Second)

	cancel()
	select {
	case <-stream.failed:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE stream did not exit immediately on ShutdownCtx cancel")
	}
}
