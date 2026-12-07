package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"vps-node/internal/agentclient"
)

const (
	UnlockNetflix        = "netflix"
	UnlockDisney         = "disney"
	UnlockYouTubePremium = "youtube_premium"
	UnlockChatGPT        = "chatgpt"
	UnlockClaude         = "claude"
	UnlockGemini         = "gemini"
)

const (
	unlockStatusTrue    = "true"
	unlockStatusFalse   = "false"
	unlockStatusReject  = "reject"
	unlockStatusUnknown = "unknown"

	unlockUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/112.0.0.0 Safari/537.36 Edg/112.0.1722.64"

	unlockFetchTimeout  = 10 * time.Second
	unlockResponseLimit = 1 << 22

	defaultMediaCookieURL = "https://raw.githubusercontent.com/1-stream/RegionRestrictionCheck/main/cookies"
	defaultNetflixURL     = "https://www.netflix.com/title/"

	defaultDisneyAPIBase = "https://disney.api.edge.bamgrid.com"
	defaultDisneyHomeURL = "https://disneyplus.com"

	defaultYouTubePremiumURL   = "https://www.youtube.com/premium"
	defaultOpenAIComplianceURL = "https://api.openai.com/compliance/cookie_requirements"
	defaultOpenAIiOSURL        = "https://ios.chat.openai.com/"
	defaultClaudeURL           = "https://claude.ai/"
	defaultGeminiURL           = "https://gemini.google.com"
)

// Hardcoded public tokens/cookies are copied from the reference project
// (slinxlink/node internal/service/unlock.go, itself ported from
// RegionRestrictionCheck). They can rot over time — when a single platform
// starts misreporting, fix its check function here only.
const (
	disneyBearer = "ZGlzbmV5JmJyb3dzZXImMS4wLjA.Cu56AgSfBTDag5NiRA81oLHkDZfu5L3CKadnefEAY84"

	netflixCookie = `flwssn=d2c72c47-49e9-48da-b7a2-2dc6d7ca9fcf; nfvdid=BQFmAAEBEMZa4XMYVzVGf9-kQ1HXumtAKsCyuBZU4QStC6CGEGIVznjNuuTerLAG8v2-9V_kYhg5uxTB5_yyrmqc02U5l1Ts74Qquezc9AE-LZKTo3kY3g%3D%3D; SecureNetflixId=v%3D3%26mac%3DAQEAEQABABSQHKcR1d0sLV0WTu0lL-BO63TKCCHAkeY.%26dt%3D1745376277212; NetflixId=v%3D3%26ct%3DBgjHlOvcAxLAAZuNS4_CJHy9NKJPzUV-9gElzTlTsmDS1B59TycR-fue7f6q7X9JQAOLttD7OnlldUtnYWXL7VUfu9q4pA0gruZKVIhScTYI1GKbyiEqKaULAXOt0PHQzgRLVTNVoXkxcbu7MYG4wm1870fZkd5qrDOEseZv2WIVk4xIeNL87EZh1vS3RZU3e-qWy2tSmfSNUC-FVDGwxbI6-hk3Zg2MbcWYd70-ghohcCSZp5WHAGXg_xWVC7FHM3aOUVTGwRCU1RgGIg4KDKGr_wsTRRw6HWKqeA..`

	youTubeCookie = `YSC=FSCWhKo2Zgw; VISITOR_PRIVACY_METADATA=CgJERRIEEgAgYQ%3D%3D; PREF=f7=4000; __Secure-YEC=CgtRWTBGTFExeV9Iayjele2yBjIKCgJERRIEEgAgYQ%3D%3D; SOCS=CAISOAgDEitib3FfaWRlbnRpdHlmcm9udGVuZHVpc2VydmVyXzIwMjQwNTI2LjAxX3AwGgV6aC1DTiACGgYIgMnpsgY; VISITOR_INFO1_LIVE=Di84mAIbgKY; __Secure-BUCKET=CGQ`
)

type unlockHTTP struct {
	noRedirect *http.Client
	follow     *http.Client

	netflixURL          string
	disneyAPIBase       string
	disneyHomeURL       string
	youTubePremiumURL   string
	openAIComplianceURL string
	openAIiOSURL        string
	claudeURL           string
	geminiURL           string
	mediaCookieURL      string
}

func newUnlockHTTP() unlockHTTP {
	noRedirect := &http.Client{
		Timeout: unlockFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return unlockHTTP{
		noRedirect:          noRedirect,
		follow:              &http.Client{Timeout: unlockFetchTimeout},
		netflixURL:          defaultNetflixURL,
		disneyAPIBase:       defaultDisneyAPIBase,
		disneyHomeURL:       defaultDisneyHomeURL,
		youTubePremiumURL:   defaultYouTubePremiumURL,
		openAIComplianceURL: defaultOpenAIComplianceURL,
		openAIiOSURL:        defaultOpenAIiOSURL,
		claudeURL:           defaultClaudeURL,
		geminiURL:           defaultGeminiURL,
		mediaCookieURL:      defaultMediaCookieURL,
	}
}

func (h *unlockHTTP) getText(ctx context.Context, client *http.Client, url string, header map[string]string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	for key, value := range header {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, unlockResponseLimit))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (h *unlockHTTP) postText(ctx context.Context, client *http.Client, url, body string, header map[string]string) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	for key, value := range header {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, unlockResponseLimit))
	if err != nil {
		return "", 0, err
	}
	return string(data), resp.StatusCode, nil
}

func (h *unlockHTTP) finalURL(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", unlockUA)
	resp, err := h.follow.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, unlockResponseLimit))
	return resp.Request.URL.String(), nil
}

type UnlockDetector struct {
	h unlockHTTP

	mediaMu       sync.Mutex
	mediaTemplate string
	mediaLoaded   bool
}

func NewUnlockDetector() *UnlockDetector {
	return &UnlockDetector{h: newUnlockHTTP()}
}

func (d *UnlockDetector) Type() string { return detectionTypeUnlock }

type unlockCheckFunc func(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error)

var unlockChecks = map[string]unlockCheckFunc{
	UnlockNetflix:        unlockCheckNetflix,
	UnlockDisney:         unlockCheckDisney,
	UnlockYouTubePremium: unlockCheckYouTubePremium,
	UnlockChatGPT:        unlockCheckChatGPT,
	UnlockClaude:         unlockCheckClaude,
	UnlockGemini:         unlockCheckGemini,
}

// Run probes every registered platform concurrently. A platform failure is
// never fatal: it degrades to a per-platform "unknown" item, so one blocked
// endpoint cannot take down the whole run.
func (d *UnlockDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	platforms := make([]string, 0, len(unlockChecks))
	for platform := range unlockChecks {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)

	items := make([]agentclient.UnlockResultItem, len(platforms))
	var wg sync.WaitGroup
	for i, platform := range platforms {
		wg.Add(1)
		go func(i int, platform string) {
			defer wg.Done()
			items[i] = d.runCheck(ctx, platform)
		}(i, platform)
	}
	wg.Wait()

	results := make([]agentclient.DetectionItem, 0, len(items))
	for _, item := range items {
		buf, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		results = append(results, buf)
	}
	return results, nil
}

func (d *UnlockDetector) runCheck(ctx context.Context, platform string) (item agentclient.UnlockResultItem) {
	defer func() {
		if p := recover(); p != nil {
			item = agentclient.UnlockResultItem{Platform: platform, Status: unlockStatusUnknown}
		}
	}()
	check, ok := unlockChecks[platform]
	if !ok {
		return agentclient.UnlockResultItem{Platform: platform, Status: unlockStatusUnknown}
	}
	item, err := check(ctx, d)
	if err != nil {
		return agentclient.UnlockResultItem{Platform: platform, Status: unlockStatusUnknown}
	}
	return item
}

func (d *UnlockDetector) mediaCookie(ctx context.Context) (string, error) {
	d.mediaMu.Lock()
	defer d.mediaMu.Unlock()
	if d.mediaLoaded {
		return d.mediaTemplate, nil
	}
	template, err := d.h.getText(ctx, d.h.follow, d.h.mediaCookieURL, nil)
	if err != nil {
		return "", err
	}
	if !strings.Contains(template, "DISNEYASSERTION") || !strings.Contains(template, "ILOVEDISNEY") {
		return "", fmt.Errorf("media cookie template is missing placeholders")
	}
	d.mediaTemplate = template
	d.mediaLoaded = true
	return d.mediaTemplate, nil
}

func (d *UnlockDetector) setMediaCookie(template string) {
	d.mediaMu.Lock()
	defer d.mediaMu.Unlock()
	d.mediaTemplate = template
	d.mediaLoaded = true
}

func unlockCheckNetflix(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockNetflix}
	header := map[string]string{
		"User-Agent":      unlockUA,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
		"Cookie":          netflixCookie,
	}
	content1, err := d.h.getText(ctx, d.h.follow, d.h.netflixURL+"81280792", header)
	if err != nil {
		return item, err
	}
	content2, err := d.h.getText(ctx, d.h.follow, d.h.netflixURL+"70143836", header)
	if err != nil {
		return item, err
	}

	blocked1 := strings.Contains(content1, "Oh no!")
	blocked2 := strings.Contains(content2, "Oh no!")
	if blocked1 && blocked2 {
		item.Status = unlockStatusReject
		return item, nil
	}
	item.Status = unlockStatusTrue
	item.Region = strings.ToUpper(extractField(content1, `"country":"`, `"`))
	return item, nil
}

func unlockCheckDisney(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockDisney}
	template, err := d.mediaCookie(ctx)
	if err != nil {
		return item, err
	}
	tokenBody, err := getLine(template, 1)
	if err != nil {
		return item, err
	}
	graphqlBody, err := getLine(template, 8)
	if err != nil {
		return item, err
	}

	body, _, err := d.h.postText(ctx, d.h.noRedirect, d.h.disneyAPIBase+"/devices",
		`{"deviceFamily":"browser","applicationRuntime":"chrome","deviceProfile":"windows","attributes":{}}`,
		map[string]string{
			"Authorization": "Bearer " + disneyBearer,
			"Content-Type":  "application/json; charset=UTF-8",
			"User-Agent":    unlockUA,
		})
	if err != nil {
		return item, err
	}
	if strings.Contains(strings.ToLower(body), "403 error") {
		item.Status = unlockStatusFalse
		return item, nil
	}
	assertion := extractField(body, `"assertion":"`, `"`)
	if assertion == "" {
		return item, fmt.Errorf("disney devices probe returned no assertion")
	}

	body, _, err = d.h.postText(ctx, d.h.noRedirect, d.h.disneyAPIBase+"/token",
		strings.ReplaceAll(tokenBody, "DISNEYASSERTION", assertion),
		map[string]string{
			"Authorization": "Bearer " + disneyBearer,
			"User-Agent":    unlockUA,
		})
	if err != nil {
		return item, err
	}
	if strings.Contains(body, "forbidden-location") || strings.Contains(strings.ToLower(body), "403 error") {
		item.Status = unlockStatusFalse
		return item, nil
	}
	refreshToken := extractField(body, `"refresh_token":"`, `"`)
	if refreshToken == "" {
		return item, fmt.Errorf("disney token probe returned no refresh_token")
	}

	body, _, err = d.h.postText(ctx, d.h.noRedirect, d.h.disneyAPIBase+"/graph/v1/device/graphql",
		strings.ReplaceAll(graphqlBody, "ILOVEDISNEY", refreshToken),
		map[string]string{
			"Authorization": disneyBearer,
			"User-Agent":    unlockUA,
		})
	if err != nil {
		return item, err
	}
	region := extractField(body, `"countryCode":"`, `"`)
	inSupported := extractField(body, `"inSupportedLocation":`, ",")

	// A failed home-page probe is ignored, mirroring the reference check.
	unavailable := false
	if finalURL, urlErr := d.h.finalURL(ctx, d.h.disneyHomeURL); urlErr == nil {
		unavailable = strings.Contains(finalURL, "preview") || strings.Contains(finalURL, "unavailable")
	}

	if region == "" || unavailable {
		item.Status = unlockStatusFalse
		return item, nil
	}
	switch inSupported {
	case "true":
		item.Region = strings.ToUpper(region)
		item.Status = unlockStatusTrue
	case "false":
		item.Region = strings.ToUpper(region)
		item.Status = unlockStatusFalse
	default:
		item.Status = unlockStatusFalse
	}
	return item, nil
}

func unlockCheckYouTubePremium(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockYouTubePremium}
	body, err := d.h.getText(ctx, d.h.follow, d.h.youTubePremiumURL, map[string]string{
		"User-Agent":      unlockUA,
		"Accept-Language": "en-US,en;q=0.9",
		"Cookie":          youTubeCookie,
	})
	if err != nil {
		return item, err
	}

	if strings.Contains(body, "www.google.cn") {
		item.Status = unlockStatusFalse
		item.Region = "CN"
		return item, nil
	}
	if strings.Contains(body, "Premium is not available in your country") {
		item.Status = unlockStatusFalse
		return item, nil
	}

	region := extractField(body, `"INNERTUBE_CONTEXT_GL":"`, `"`)
	if region == "" {
		region = "UNKNOWN"
	}
	if strings.Contains(body, "ad-free") {
		item.Region = region
		item.Status = unlockStatusTrue
		return item, nil
	}
	item.Status = unlockStatusFalse
	return item, nil
}

func unlockCheckChatGPT(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockChatGPT}
	compliance, err := d.h.getText(ctx, d.h.follow, d.h.openAIComplianceURL, map[string]string{
		"Authorization": "Bearer null",
		"Accept":        "*/*",
		"Content-Type":  "application/json",
	})
	if err != nil {
		return item, err
	}
	ios, err := d.h.getText(ctx, d.h.follow, d.h.openAIiOSURL, map[string]string{
		"User-Agent": unlockUA,
	})
	if err != nil {
		return item, err
	}

	// r1: web probe reports an unsupported country; r2: ios probe mentions a
	// VPN warning. Both clean → available, both dirty → unavailable, mixed →
	// restricted (only one surface works).
	r1 := strings.Contains(strings.ToLower(compliance), "unsupported_country")
	r2 := strings.Contains(strings.ToLower(ios), "vpn")
	switch {
	case !r1 && !r2:
		item.Status = unlockStatusTrue
	case r1 && r2:
		item.Status = unlockStatusFalse
	default:
		item.Status = unlockStatusReject
	}
	return item, nil
}

func unlockCheckClaude(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockClaude}
	finalURL, err := d.h.finalURL(ctx, d.h.claudeURL)
	if err != nil {
		return item, err
	}
	if strings.Contains(finalURL, "app-unavailable-in-region") {
		item.Status = unlockStatusFalse
		return item, nil
	}
	item.Status = unlockStatusTrue
	return item, nil
}

// 45631641 is Gemini's region-availability switch embedded in the page's
// escaped JSON; the regex tolerates the escaped form (\"45631641\":true).
var geminiFlag = regexp.MustCompile(`45631641\\?":true`)

func unlockCheckGemini(ctx context.Context, d *UnlockDetector) (agentclient.UnlockResultItem, error) {
	item := agentclient.UnlockResultItem{Platform: UnlockGemini}
	body, err := d.h.getText(ctx, d.h.follow, d.h.geminiURL, map[string]string{
		"User-Agent": unlockUA,
	})
	if err != nil {
		return item, err
	}
	if geminiFlag.MatchString(body) {
		item.Status = unlockStatusTrue
		return item, nil
	}
	item.Status = unlockStatusFalse
	return item, nil
}

func extractField(content, prefix, suffix string) string {
	idx := strings.Index(content, prefix)
	if idx < 0 {
		return ""
	}
	idx += len(prefix)
	end := strings.Index(content[idx:], suffix)
	if end < 0 {
		return ""
	}
	return content[idx : idx+end]
}

func getLine(content string, n int) (string, error) {
	lines := strings.Split(content, "\n")
	if n < 1 || n > len(lines) {
		return "", fmt.Errorf("media cookie template has no line %d", n)
	}
	return strings.TrimSpace(lines[n-1]), nil
}
