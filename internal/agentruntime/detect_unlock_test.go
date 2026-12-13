package agentruntime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/agentclient"
)

const disneyTestTemplate = `{"grant_type":"urn:ietf:params:oauth:grant-type:token-exchange","assertion":"DISNEYASSERTION"}
line2
line3
line4
line5
line6
line7
{"query":"device","variables":{"refreshToken":"ILOVEDISNEY"}}
line9`

func newTestUnlockDetector() *UnlockDetector {
	return &UnlockDetector{h: newUnlockHTTP()}
}

func closedServerURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	return url
}

func decodeUnlockResults(t *testing.T, raw []agentclient.DetectionItem) map[string]agentclient.UnlockResultItem {
	t.Helper()
	out := make(map[string]agentclient.UnlockResultItem, len(raw))
	for _, item := range raw {
		var decoded agentclient.UnlockResultItem
		if err := json.Unmarshal(item, &decoded); err != nil {
			t.Fatalf("decode unlock item %s: %v", item, err)
		}
		if _, dup := out[decoded.Platform]; dup {
			t.Fatalf("duplicate platform in results: %s", decoded.Platform)
		}
		out[decoded.Platform] = decoded
	}
	return out
}

func stubJSON(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUnlockCheckNetflix(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/title/81280792", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" || r.Header.Get("User-Agent") == "" {
			t.Errorf("netflix probe must send UA and cookie, got %q %q", r.Header.Get("Cookie"), r.Header.Get("User-Agent"))
		}
		_, _ = w.Write([]byte(`<html>{"country":"us","page":"title"}</html>`))
	})
	mux.HandleFunc("/title/70143836", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>{"country":"us"}</html>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	d := newTestUnlockDetector()
	d.h.netflixURL = srv.URL + "/title/"
	item, err := unlockCheckNetflix(context.Background(), d)
	if err != nil {
		t.Fatalf("netflix true: %v", err)
	}
	if item.Platform != UnlockNetflix || item.Status != unlockStatusTrue || item.Region != "US" {
		t.Fatalf("unexpected netflix item: %+v", item)
	}

	blocked := stubJSON(t, http.StatusOK, `<html>Oh no! Page not available</html>`)
	d = newTestUnlockDetector()
	d.h.netflixURL = strings.TrimSuffix(blocked.URL, "/") + "/title/"
	item, err = unlockCheckNetflix(context.Background(), d)
	if err != nil {
		t.Fatalf("netflix reject: %v", err)
	}
	if item.Status != unlockStatusReject || item.Region != "" {
		t.Fatalf("both titles blocked must be reject without region: %+v", item)
	}

	mixed := http.NewServeMux()
	mixed.HandleFunc("/title/81280792", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`Oh no!`))
	})
	mixed.HandleFunc("/title/70143836", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>{"country":"JP"}</html>`))
	})
	mixedSrv := httptest.NewServer(mixed)
	t.Cleanup(mixedSrv.Close)
	d = newTestUnlockDetector()
	d.h.netflixURL = mixedSrv.URL + "/title/"
	item, err = unlockCheckNetflix(context.Background(), d)
	if err != nil {
		t.Fatalf("netflix mixed: %v", err)
	}
	if item.Status != unlockStatusTrue {
		t.Fatalf("one passing title must stay true: %+v", item)
	}
}

func disneyTestProbe(t *testing.T, devicesBody, tokenBody, graphqlBody string, homeRedirect string) (*UnlockDetector, *disneyProbeCapture) {
	t.Helper()
	capture := &disneyProbeCapture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capture.devicesAuth = r.Header.Get("Authorization")
		capture.devicesBody = string(body)
		if devicesBody != "" {
			_, _ = w.Write([]byte(devicesBody))
			return
		}
		_, _ = w.Write([]byte(`{"assertion":"ASSERT-1"}`))
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capture.tokenAuth = r.Header.Get("Authorization")
		capture.tokenBody = string(body)
		_, _ = w.Write([]byte(tokenBody))
	})
	mux.HandleFunc("/graph/v1/device/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capture.graphqlAuth = r.Header.Get("Authorization")
		capture.graphqlBody = string(body)
		_, _ = w.Write([]byte(graphqlBody))
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)

	homeMux := http.NewServeMux()
	homeMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if homeRedirect != "" && r.URL.Path != homeRedirect {
			http.Redirect(w, r, homeRedirect, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("disney home"))
	})
	home := httptest.NewServer(homeMux)
	t.Cleanup(home.Close)

	d := newTestUnlockDetector()
	d.setMediaCookie(disneyTestTemplate)
	d.h.disneyAPIBase = api.URL
	d.h.disneyHomeURL = home.URL
	return d, capture
}

type disneyProbeCapture struct {
	devicesAuth string
	devicesBody string
	tokenAuth   string
	tokenBody   string
	graphqlAuth string
	graphqlBody string
}

func TestUnlockCheckDisneySupported(t *testing.T) {
	d, capture := disneyTestProbe(t, "",
		`{"refresh_token":"REFRESHED","token":"x"}`,
		`{"data":{"DEVICE":{"countryCode":"us","inSupportedLocation":true,"mediaRights":[]}}}`, "")
	item, err := unlockCheckDisney(context.Background(), d)
	if err != nil {
		t.Fatalf("disney supported: %v", err)
	}
	if item.Platform != UnlockDisney || item.Status != unlockStatusTrue || item.Region != "US" {
		t.Fatalf("unexpected disney item: %+v", item)
	}
	if !strings.Contains(capture.devicesAuth, disneyBearer) {
		t.Fatalf("devices probe must send the fixed bearer, got %q", capture.devicesAuth)
	}
	if !strings.Contains(capture.tokenBody, "ASSERT-1") || strings.Contains(capture.tokenBody, "DISNEYASSERTION") {
		t.Fatalf("token body must carry the substituted assertion, got %q", capture.tokenBody)
	}
	if !strings.Contains(capture.graphqlBody, "REFRESHED") || strings.Contains(capture.graphqlBody, "ILOVEDISNEY") {
		t.Fatalf("graphql body must carry the substituted refresh token, got %q", capture.graphqlBody)
	}
}

func TestUnlockCheckDisneyUnsupportedButLocated(t *testing.T) {
	d, _ := disneyTestProbe(t, "",
		`{"refresh_token":"REFRESHED"}`,
		`{"data":{"DEVICE":{"countryCode":"cn","inSupportedLocation":false,"mediaRights":[]}}}`, "")
	item, err := unlockCheckDisney(context.Background(), d)
	if err != nil {
		t.Fatalf("disney unsupported: %v", err)
	}
	if item.Status != unlockStatusFalse || item.Region != "CN" {
		t.Fatalf("inSupportedLocation=false must be false with region: %+v", item)
	}
}

func TestUnlockCheckDisneyBlockedSteps(t *testing.T) {
	cases := []struct {
		name        string
		devicesBody string
		tokenBody   string
	}{
		{"devices 403", `{"error":"403 Error"}`, ""},
		{"token forbidden-location", "", `{"error":"forbidden-location"}`},
		{"token 403", "", `{"error":"403 error"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := disneyTestProbe(t, tc.devicesBody, tc.tokenBody, `{"data":{}}`, "")
			item, err := unlockCheckDisney(context.Background(), d)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if item.Status != unlockStatusFalse {
				t.Fatalf("%s must be false, got %+v", tc.name, item)
			}
		})
	}

	d, _ := disneyTestProbe(t, "", `{"refresh_token":"REFRESHED"}`,
		`{"data":{"DEVICE":{"countryCode":"us","inSupportedLocation":true,"mediaRights":[]}}}`, "/preview")
	item, err := unlockCheckDisney(context.Background(), d)
	if err != nil {
		t.Fatalf("preview redirect: %v", err)
	}
	if item.Status != unlockStatusFalse {
		t.Fatalf("preview redirect must be false, got %+v", item)
	}
}

func TestUnlockCheckDisneyTemplateFailureIsUnknown(t *testing.T) {
	d := newTestUnlockDetector()
	d.h.mediaCookieURL = closedServerURL(t)
	if _, err := unlockCheckDisney(context.Background(), d); err == nil {
		t.Fatal("unreachable template must fail the disney probe")
	}
	item := d.runCheck(context.Background(), UnlockDisney)
	if item.Platform != UnlockDisney || item.Status != unlockStatusUnknown || item.Region != "" {
		t.Fatalf("template failure must degrade to unknown: %+v", item)
	}
}

func TestUnlockCheckDisneyTemplateLazyFetchIsCached(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(disneyTestTemplate))
	}))
	t.Cleanup(srv.Close)

	d := newTestUnlockDetector()
	d.h.mediaCookieURL = srv.URL
	graphql := stubJSON(t, http.StatusOK, `{"data":{"DEVICE":{"countryCode":"us","inSupportedLocation":true,"mediaRights":[]}}}`)
	t.Cleanup(graphql.Close)
	home := stubJSON(t, http.StatusOK, "home")
	t.Cleanup(home.Close)

	// Stop after the template fetch: later steps only need the cached lines.
	d.h.disneyAPIBase = closedServerURL(t)
	if _, err := unlockCheckDisney(context.Background(), d); err == nil {
		t.Fatal("api failure expected after template fetch")
	}
	if _, err := unlockCheckDisney(context.Background(), d); err == nil {
		t.Fatal("second attempt expected to fail at the api step")
	}
	if hits.Load() != 1 {
		t.Fatalf("template must be fetched once and cached, got %d hits", hits.Load())
	}
	if cached, err := d.mediaCookie(context.Background()); err != nil || cached != disneyTestTemplate {
		t.Fatalf("cached template mismatch: %q %v", cached, err)
	}
}

func TestUnlockCheckYouTubePremium(t *testing.T) {
	mk := func(body string) *UnlockDetector {
		srv := stubJSON(t, http.StatusOK, body)
		t.Cleanup(srv.Close)
		d := newTestUnlockDetector()
		d.h.youTubePremiumURL = srv.URL + "/premium"
		return d
	}

	item, err := unlockCheckYouTubePremium(context.Background(), mk(`"INNERTUBE_CONTEXT_GL":"jp" ... ad-free`))
	if err != nil {
		t.Fatalf("youtube true: %v", err)
	}
	if item.Status != unlockStatusTrue || item.Region != "jp" {
		t.Fatalf("ad-free page must be true with the verbatim region: %+v", item)
	}

	item, err = unlockCheckYouTubePremium(context.Background(), mk(`ad-free without region`))
	if err != nil {
		t.Fatalf("youtube true fallback: %v", err)
	}
	if item.Status != unlockStatusTrue || item.Region != "UNKNOWN" {
		t.Fatalf("missing region must fall back to UNKNOWN: %+v", item)
	}

	item, err = unlockCheckYouTubePremium(context.Background(), mk(`redirected to www.google.cn`))
	if err != nil {
		t.Fatalf("youtube cn: %v", err)
	}
	if item.Status != unlockStatusFalse || item.Region != "CN" {
		t.Fatalf("google.cn page must be false/CN: %+v", item)
	}

	item, err = unlockCheckYouTubePremium(context.Background(), mk(`Premium is not available in your country`))
	if err != nil {
		t.Fatalf("youtube blocked: %v", err)
	}
	if item.Status != unlockStatusFalse || item.Region != "" {
		t.Fatalf("not-available page must be false without region: %+v", item)
	}

	item, err = unlockCheckYouTubePremium(context.Background(), mk(`nothing useful here`))
	if err != nil {
		t.Fatalf("youtube plain: %v", err)
	}
	if item.Status != unlockStatusFalse {
		t.Fatalf("page without ad-free must be false: %+v", item)
	}
}

func chatgptTestProbe(t *testing.T, compliance, ios string) *UnlockDetector {
	t.Helper()
	mux := http.NewServeMux()
	var gotAuth atomic.Value
	mux.HandleFunc("/compliance/cookie_requirements", func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(compliance))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Errorf("ios probe must send a user agent")
		}
		_, _ = w.Write([]byte(ios))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	d := newTestUnlockDetector()
	d.h.openAIComplianceURL = srv.URL + "/compliance/cookie_requirements"
	d.h.openAIiOSURL = srv.URL + "/"
	return d
}

func TestUnlockCheckChatGPT(t *testing.T) {
	cases := []struct {
		name       string
		compliance string
		ios        string
		want       string
	}{
		{"clean", `{"result":"ok"}`, `welcome to chat`, unlockStatusTrue},
		{"both blocked", `unsupported_country`, `vpn required`, unlockStatusFalse},
		{"ios only", `{"result":"ok"}`, `vpn detected`, unlockStatusReject},
		{"web only", `Unsupported_Country`, `welcome`, unlockStatusReject},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := chatgptTestProbe(t, tc.compliance, tc.ios)
			item, err := unlockCheckChatGPT(context.Background(), d)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if item.Platform != UnlockChatGPT || item.Status != tc.want {
				t.Fatalf("%s: got %+v, want %s", tc.name, item, tc.want)
			}
		})
	}
}

func TestUnlockCheckChatGPTSendsBearerNull(t *testing.T) {
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/compliance/cookie_requirements", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`ok`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	d := newTestUnlockDetector()
	d.h.openAIComplianceURL = srv.URL + "/compliance/cookie_requirements"
	d.h.openAIiOSURL = srv.URL + "/"
	if _, err := unlockCheckChatGPT(context.Background(), d); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if gotAuth != "Bearer null" {
		t.Fatalf("compliance probe must send `Bearer null`, got %q", gotAuth)
	}
}

func TestUnlockCheckClaude(t *testing.T) {
	available := stubJSON(t, http.StatusOK, "claude home")
	t.Cleanup(available.Close)
	d := newTestUnlockDetector()
	d.h.claudeURL = available.URL + "/"
	item, err := unlockCheckClaude(context.Background(), d)
	if err != nil {
		t.Fatalf("claude available: %v", err)
	}
	if item.Platform != UnlockClaude || item.Status != unlockStatusTrue {
		t.Fatalf("claude home must be true: %+v", item)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app-unavailable-in-region", http.StatusFound)
	})
	mux.HandleFunc("/app-unavailable-in-region", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("unavailable"))
	})
	blocked := httptest.NewServer(mux)
	t.Cleanup(blocked.Close)
	d = newTestUnlockDetector()
	d.h.claudeURL = blocked.URL + "/"
	item, err = unlockCheckClaude(context.Background(), d)
	if err != nil {
		t.Fatalf("claude blocked: %v", err)
	}
	if item.Status != unlockStatusFalse {
		t.Fatalf("unavailable-in-region redirect must be false: %+v", item)
	}
}

func TestUnlockCheckGemini(t *testing.T) {
	open := stubJSON(t, http.StatusOK, `{"response":"22",\"45631641\":true,"x":1}`)
	t.Cleanup(open.Close)
	d := newTestUnlockDetector()
	d.h.geminiURL = open.URL
	item, err := unlockCheckGemini(context.Background(), d)
	if err != nil {
		t.Fatalf("gemini open: %v", err)
	}
	if item.Platform != UnlockGemini || item.Status != unlockStatusTrue {
		t.Fatalf("escaped flag must mean open: %+v", item)
	}

	plain := stubJSON(t, http.StatusOK, `{"response":"22","45631641":true}`)
	t.Cleanup(plain.Close)
	d = newTestUnlockDetector()
	d.h.geminiURL = plain.URL
	item, err = unlockCheckGemini(context.Background(), d)
	if err != nil {
		t.Fatalf("gemini plain: %v", err)
	}
	if item.Status != unlockStatusTrue {
		t.Fatalf("plain flag must mean open: %+v", item)
	}

	closed := stubJSON(t, http.StatusOK, `{"response":"22","45631641":false}`)
	t.Cleanup(closed.Close)
	d = newTestUnlockDetector()
	d.h.geminiURL = closed.URL
	item, err = unlockCheckGemini(context.Background(), d)
	if err != nil {
		t.Fatalf("gemini closed: %v", err)
	}
	if item.Status != unlockStatusFalse {
		t.Fatalf("missing flag must mean closed: %+v", item)
	}
}

func unlockTestWorld(t *testing.T) *UnlockDetector {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/title/81280792", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"country":"us"}`))
	})
	mux.HandleFunc("/title/70143836", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"country":"us"}`))
	})
	mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"assertion":"A"}`))
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"refresh_token":"R"}`))
	})
	mux.HandleFunc("/graph/v1/device/graphql", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"DEVICE":{"countryCode":"us","inSupportedLocation":true,"mediaRights":[]}}}`))
	})
	mux.HandleFunc("/premium", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`"INNERTUBE_CONTEXT_GL":"US" ad-free`))
	})
	mux.HandleFunc("/compliance/cookie_requirements", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`ok`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`ok`))
	})
	mux.HandleFunc("/gemini", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`\"45631641\":true`))
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)

	home := stubJSON(t, http.StatusOK, "home")
	t.Cleanup(home.Close)
	template := stubJSON(t, http.StatusOK, disneyTestTemplate)
	t.Cleanup(template.Close)

	d := newTestUnlockDetector()
	h := d.h
	h.netflixURL = api.URL + "/title/"
	h.disneyAPIBase = api.URL
	h.disneyHomeURL = home.URL
	h.youTubePremiumURL = api.URL + "/premium"
	h.openAIComplianceURL = api.URL + "/compliance/cookie_requirements"
	h.openAIiOSURL = api.URL + "/ios"
	h.claudeURL = home.URL + "/claude"
	h.geminiURL = api.URL + "/gemini"
	h.mediaCookieURL = template.URL + "/cookies"
	d.h = h
	return d
}

func TestUnlockDetectorRunAllPlatformsSorted(t *testing.T) {
	d := unlockTestWorld(t)
	for _, params := range []json.RawMessage{nil, json.RawMessage(`{"anything":true}`)} {
		raw, err := d.Run(context.Background(), params)
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(raw) != len(unlockChecks) {
			t.Fatalf("expected %d items, got %d", len(unlockChecks), len(raw))
		}
		results := decodeUnlockResults(t, raw)
		platforms := make([]string, 0, len(raw))
		for _, item := range raw {
			var decoded agentclient.UnlockResultItem
			if err := json.Unmarshal(item, &decoded); err != nil {
				t.Fatalf("decode: %v", err)
			}
			platforms = append(platforms, decoded.Platform)
		}
		want := []string{UnlockChatGPT, UnlockClaude, UnlockDisney, UnlockGemini, UnlockNetflix, UnlockYouTubePremium}
		if strings.Join(platforms, ",") != strings.Join(want, ",") {
			t.Fatalf("items must be sorted by platform, got %v", platforms)
		}
		if results[UnlockNetflix].Status != unlockStatusTrue || results[UnlockNetflix].Region != "US" {
			t.Fatalf("unexpected netflix result: %+v", results[UnlockNetflix])
		}
		if results[UnlockDisney].Status != unlockStatusTrue || results[UnlockDisney].Region != "US" {
			t.Fatalf("unexpected disney result: %+v", results[UnlockDisney])
		}
		if results[UnlockYouTubePremium].Status != unlockStatusTrue || results[UnlockYouTubePremium].Region != "US" {
			t.Fatalf("unexpected youtube result: %+v", results[UnlockYouTubePremium])
		}
		if results[UnlockChatGPT].Status != unlockStatusTrue || results[UnlockClaude].Status != unlockStatusTrue ||
			results[UnlockGemini].Status != unlockStatusTrue {
			t.Fatalf("healthy stubs must yield true everywhere: %+v", results)
		}
	}
}

func TestUnlockDetectorRunDegradesFailedPlatformsToUnknown(t *testing.T) {
	d := unlockTestWorld(t)
	d.h.netflixURL = closedServerURL(t) + "/title/"
	d.h.mediaCookieURL = closedServerURL(t)

	raw, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run must not fail on per-platform errors: %v", err)
	}
	results := decodeUnlockResults(t, raw)
	if results[UnlockNetflix].Status != unlockStatusUnknown {
		t.Fatalf("unreachable netflix must be unknown: %+v", results[UnlockNetflix])
	}
	if results[UnlockDisney].Status != unlockStatusUnknown {
		t.Fatalf("unreachable disney template must be unknown: %+v", results[UnlockDisney])
	}
	for _, platform := range []string{UnlockYouTubePremium, UnlockChatGPT, UnlockClaude, UnlockGemini} {
		if results[platform].Status != unlockStatusTrue {
			t.Fatalf("%s must stay unaffected, got %+v", platform, results[platform])
		}
	}
}

func TestUnlockDetectorRunRecoversPanics(t *testing.T) {
	original := unlockChecks[UnlockGemini]
	unlockChecks[UnlockGemini] = func(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
		panic("boom")
	}
	t.Cleanup(func() { unlockChecks[UnlockGemini] = original })

	d := unlockTestWorld(t)
	raw, err := d.Run(context.Background(), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	results := decodeUnlockResults(t, raw)
	if results[UnlockGemini].Status != unlockStatusUnknown {
		t.Fatalf("panicking platform must degrade to unknown: %+v", results[UnlockGemini])
	}
	if results[UnlockNetflix].Status != unlockStatusTrue {
		t.Fatalf("other platforms must be unaffected: %+v", results)
	}
}

func TestUnlockDetectorImplementsDetector(t *testing.T) {
	var d Detector = NewUnlockDetector()
	if d.Type() != detectionTypeUnlock {
		t.Fatalf("detector type = %q, want %q", d.Type(), detectionTypeUnlock)
	}
}

func TestExtractFieldAndGetLine(t *testing.T) {
	if got := extractField(`a"key":"value"b`, `"key":"`, `"`); got != "value" {
		t.Fatalf("extractField = %q", got)
	}
	if got := extractField("no match", `"x":"`, `"`); got != "" {
		t.Fatalf("extractField must return empty without the prefix, got %q", got)
	}
	template := "one\ntwo\nthree"
	for i, want := range []string{"one", "two", "three"} {
		got, err := getLine(template, i+1)
		if err != nil || got != want {
			t.Fatalf("getLine(%d) = %q %v, want %q", i+1, got, err, want)
		}
	}
	if _, err := getLine(template, 4); err == nil {
		t.Fatal("getLine beyond the end must fail")
	}
	if _, err := getLine(template, 0); err == nil {
		t.Fatal("getLine(0) must fail")
	}
}

func TestUnlockStatusCodesDoNotFalsePositiveOn403Or429Or5xx(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway} {
		srv := stubJSON(t, status, "access denied / rate limited / error")
		d := newTestUnlockDetector()
		d.h.netflixURL = srv.URL + "/title/"
		d.h.openAIComplianceURL = srv.URL + "/compliance"
		d.h.openAIiOSURL = srv.URL + "/ios"
		d.h.claudeURL = srv.URL + "/"
		d.h.youTubePremiumURL = srv.URL + "/premium"
		d.h.geminiURL = srv.URL + "/gemini"

		for _, platform := range []string{UnlockNetflix, UnlockChatGPT, UnlockClaude, UnlockYouTubePremium, UnlockGemini} {
			item := d.runCheck(ctx, platform)
			if item.Status != unlockStatusUnknown {
				t.Fatalf("HTTP %d on %s must degrade to unknown (never true), got %+v", status, platform, item)
			}
		}
	}

	// ChatGPT 403 WITH explicit unsupported_country/vpn markers still reports false.
	mux := http.NewServeMux()
	mux.HandleFunc("/compliance", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":"unsupported_country"}}`))
	})
	mux.HandleFunc("/ios", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`VPN access denied`))
	})
	gptBlocked := httptest.NewServer(mux)
	t.Cleanup(gptBlocked.Close)
	d := newTestUnlockDetector()
	d.h.openAIComplianceURL = gptBlocked.URL + "/compliance"
	d.h.openAIiOSURL = gptBlocked.URL + "/ios"
	item, err := unlockCheckChatGPT(ctx, d)
	if err != nil || item.Status != unlockStatusFalse {
		t.Fatalf("chatgpt 403 with explicit markers must return false, got item=%+v err=%v", item, err)
	}

	// Netflix 404 on both titles is treated as region-blocked (reject).
	nf404 := stubJSON(t, http.StatusNotFound, "Not Found")
	d = newTestUnlockDetector()
	d.h.netflixURL = nf404.URL + "/title/"
	item, err = unlockCheckNetflix(ctx, d)
	if err != nil || item.Status != unlockStatusReject {
		t.Fatalf("netflix 404 on both titles must return reject, got item=%+v err=%v", item, err)
	}
}

func TestUnlockMediaTemplateTTLExpiryAndNonBlockingMutex(t *testing.T) {
	var hits atomic.Int32
	inFlight := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(inFlight)
			<-release
		}
		_, _ = w.Write([]byte(disneyTestTemplate))
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	d := NewUnlockDetector()
	d.h.mediaCookieURL = srv.URL
	d.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	// Verify mediaMu is NOT held during the HTTP fetch (another goroutine can
	// acquire mediaMu while the first request is in flight).
	done := make(chan error, 1)
	go func() {
		_, err := d.mediaCookie(context.Background())
		done <- err
	}()
	<-inFlight
	if !d.mediaMu.TryLock() {
		close(release)
		t.Fatal("mediaMu must not be held across network HTTP request")
	}
	d.mediaMu.Unlock()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first mediaCookie fetch: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 hit, got %d", hits.Load())
	}

	// Within 24h TTL, cached value is returned without hitting network.
	clockMu.Lock()
	now = now.Add(mediaTemplateTTL - time.Minute)
	clockMu.Unlock()
	if _, err := d.mediaCookie(context.Background()); err != nil {
		t.Fatalf("cached mediaCookie: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected cached hit within TTL, got %d", hits.Load())
	}

	// Past 24h TTL, template is refetched.
	clockMu.Lock()
	now = now.Add(2 * time.Minute)
	clockMu.Unlock()
	if _, err := d.mediaCookie(context.Background()); err != nil {
		t.Fatalf("refetch mediaCookie after TTL: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected refetch after 24h TTL, got %d hits", hits.Load())
	}
}
