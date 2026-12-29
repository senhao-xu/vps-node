package agentclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/agentstate"
	"vps-node/internal/agentupdate"
)

const (
	defaultMaxAttempts = 4
	defaultBaseDelay   = 500 * time.Millisecond
	defaultMaxDelay    = 8 * time.Second
	requestTimeout     = 15 * time.Second
)

type Client struct {
	base        string
	key         string
	hc          *http.Client
	maxAttempts int
	baseDelay   time.Duration
	maxDelay    time.Duration
	randomize   func(n int) int
}

func New(baseURL string) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("panel base URL is required")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid panel base URL %q", baseURL)
	}
	return &Client{
		base:        base,
		hc:          &http.Client{Timeout: requestTimeout},
		maxAttempts: defaultMaxAttempts,
		baseDelay:   defaultBaseDelay,
		maxDelay:    defaultMaxDelay,
		randomize:   rand.IntN,
	}, nil
}

func (c *Client) SetKey(key string) {
	c.key = key
}

type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("panel %d %s: %s", e.Status, e.Code, e.Message)
}

func (e *APIError) Retryable() bool {
	return e.Status == http.StatusRequestTimeout ||
		e.Status == http.StatusTooManyRequests ||
		e.Status >= 500
}

// ServerIDMismatchCode is the heartbeat error code for an Agent whose
// configured server_id disagrees with the server its key belongs to. The
// panel refuses such a heartbeat before recording anything; the Agent treats
// the code as fatal and exits.
const ServerIDMismatchCode = "server_id_mismatch"

type HopRule struct {
	NodeID int64 `json:"node_id"`
	Start  int   `json:"start"`
	End    int   `json:"end"`
	Port   int   `json:"port"`
}

type HopConfig struct {
	Backend string    `json:"backend"`
	Rules   []HopRule `json:"rules,omitempty"`
}

type HopStatus struct {
	Backend string    `json:"backend"`
	IPv4    bool      `json:"ipv4"`
	IPv6    bool      `json:"ipv6"`
	Error   string    `json:"error,omitempty"`
	Rules   []HopRule `json:"rules,omitempty"`
}

type HeartbeatRequest struct {
	Activity     *agentstate.Activity `json:"activity,omitempty"`
	Stopped      bool                 `json:"stopped,omitempty"`
	Instance     string               `json:"instance,omitempty"`
	HopStatus    *HopStatus           `json:"hy2_status,omitempty"`
	UpdateArch   string               `json:"update_arch,omitempty"`
	UpdateStatus *agentupdate.Status  `json:"update_status,omitempty"`
	Version      string               `json:"version"`
	// Digest identifies the Agent code (deploy/agent-digest.sh); omitted by
	// builds without one.
	Digest         string  `json:"digest,omitempty"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemoryPercent  float64 `json:"memory_percent"`
	DiskPercent    float64 `json:"disk_percent"`
	UptimeSeconds  int64   `json:"uptime_seconds"`
	LastApplyError string  `json:"last_apply_error,omitempty"`
	// A nil revision means this process has yet to confirm the running config.
	AppliedRevision   *int64 `json:"applied_revision,omitempty"`
	AppliedGeneration string `json:"applied_generation,omitempty"`
	LastSyncAt        int64  `json:"last_sync_at,omitempty"`
	LastSyncError     string `json:"last_sync_error,omitempty"`
	PublicIP          string `json:"public_ip,omitempty"`
	PublicIPv6        string `json:"public_ipv6,omitempty"`
	// PublicIPv6ProbeFailed marks an inconclusive IPv6 lookup: the host has an
	// IPv6 route but the probe could not confirm an address. It must not be
	// read as "no IPv6".
	PublicIPv6ProbeFailed bool `json:"public_ipv6_probe_failed,omitempty"`
	// PublicIPRefreshed marks the addresses of this heartbeat as the outcome of
	// a forced re-probe requested by the panel (RefreshPublicIP), so the panel
	// can tell that an on-demand refresh has completed.
	PublicIPRefreshed bool `json:"public_ip_refreshed,omitempty"`
	// ServerID is the server the Agent is configured to serve. It never
	// selects the server (the key does); the panel refuses the heartbeat
	// before recording anything when it disagrees with the key's server, so a
	// misconfigured Agent cannot report metrics or liveness for another
	// server. Older panels ignore the field.
	ServerID int64 `json:"server_id,omitempty"`
}

type HeartbeatResponse struct {
	Live                     bool        `json:"live"`
	Disabled                 bool        `json:"disabled"`
	Generation               string      `json:"generation"`
	Update                   *UpdateTask `json:"update,omitempty"`
	OK                       bool        `json:"ok"`
	ServerID                 int64       `json:"server_id"`
	ServerRevision           int64       `json:"server_revision"`
	HeartbeatIntervalSeconds int         `json:"heartbeat_interval_seconds"`
	TrafficSeq               int64       `json:"traffic_seq"`
	DeviceSeq                int64       `json:"device_seq"`
	VisitSeq                 int64       `json:"visit_seq"`
	DetectionEpoch           int64       `json:"detection_epoch"`
	// PanelVersion is the panel build version (optional extension field;
	// empty or "dev" on builds without injection means unknown). Agents use
	// it to warn about agent/panel version drift.
	PanelVersion string `json:"panel_version,omitempty"`
	// ExpectedAgentDigest is the Agent code digest of the panel build
	// (optional extension field; omitted by builds without one). Agents that
	// know their own digest warn about code drift only when the two differ.
	ExpectedAgentDigest string `json:"expected_agent_digest,omitempty"`
	// RefreshPublicIP asks the agent to drop its cached public IP probe
	// results, re-probe both address families and report them back.
	RefreshPublicIP bool `json:"refresh_public_ip,omitempty"`
	// CollectionVisits mirrors the panel's collection.visits setting so the
	// agent can stop buffering and uploading visits immediately when disabled.
	// Nil when talking to an older panel that omits the field.
	CollectionVisits *bool `json:"collection_visits,omitempty"`
	// PeerDeviceIPs lists active device IPs observed on other online servers
	// for users with device_limit > 0 authorized on this server.
	PeerDeviceIPs map[int64][]string `json:"peer_device_ips,omitempty"`
}

type UpdateTask struct {
	TaskID   string               `json:"task_id"`
	Manifest agentupdate.Manifest `json:"manifest"`
}

type UserNode struct {
	ID         int64          `json:"id"`
	Protocol   string         `json:"protocol"`
	Port       int            `json:"port"`
	Credential map[string]any `json:"credential"`
}

type User struct {
	ID             int64      `json:"id"`
	UUID           string     `json:"uuid"`
	Status         string     `json:"status"`
	TransferEnable int64      `json:"transfer_enable"`
	U              int64      `json:"u"`
	D              int64      `json:"d"`
	SpeedLimit     int64      `json:"speed_limit"`
	DeviceLimit    int64      `json:"device_limit"`
	ExpiresAt      *string    `json:"expires_at"`
	Nodes          []UserNode `json:"nodes"`
}

type ConfigResponse struct {
	Hopping         *HopConfig `json:"hy2_forwarding,omitempty"`
	Status          string     `json:"status"`
	Revision        int64      `json:"revision"`
	Generation      string     `json:"generation"`
	RendererVersion string     `json:"renderer_version"`
	Config          *struct {
		Singbox json.RawMessage `json:"singbox"`
	} `json:"config"`
	Users []User `json:"users"`
}

type TrafficRecord struct {
	UserID     int64  `json:"user_id"`
	NodeID     int64  `json:"node_id"`
	U          int64  `json:"u"`
	D          int64  `json:"d"`
	RecordedAt string `json:"recorded_at"`
}

type TrafficBatch struct {
	BatchSeq int64           `json:"batch_seq"`
	Records  []TrafficRecord `json:"records"`
}

type TrafficAck struct {
	Accepted bool  `json:"accepted"`
	BatchSeq int64 `json:"batch_seq"`
	Records  int64 `json:"records"`
}

type DeviceReport struct {
	UserID int64    `json:"user_id"`
	NodeID int64    `json:"node_id"`
	IPs    []string `json:"ips"`
	Online int      `json:"online"`
}

type DeviceBatch struct {
	BatchSeq   int64          `json:"batch_seq"`
	RecordedAt string         `json:"recorded_at"`
	Devices    []DeviceReport `json:"devices"`
}

type DeviceAck struct {
	Accepted bool  `json:"accepted"`
	BatchSeq int64 `json:"batch_seq"`
	Devices  int64 `json:"devices"`
}

type VisitRecord struct {
	UserID     int64  `json:"user_id"`
	NodeID     int64  `json:"node_id"`
	DestHost   string `json:"dest_host"`
	DestPort   int    `json:"dest_port"`
	Network    string `json:"network"`
	ClientIP   string `json:"client_ip,omitempty"`
	Upload     int64  `json:"upload"`
	Download   int64  `json:"download"`
	RecordedAt string `json:"recorded_at"`
}

type VisitBatch struct {
	BatchSeq int64         `json:"batch_seq"`
	Records  []VisitRecord `json:"records"`
}

type VisitAck struct {
	Accepted bool  `json:"accepted"`
	BatchSeq int64 `json:"batch_seq"`
	Records  int64 `json:"records"`
}

type DetectionRunOffer struct {
	ID     int64           `json:"id"`
	Type   string          `json:"type"`
	Params json.RawMessage `json:"params,omitempty"`
}

type DetectionPendingResponse struct {
	Epoch int64               `json:"epoch"`
	Runs  []DetectionRunOffer `json:"runs"`
}

type IPResultItem struct {
	Source    string  `json:"source"`
	IPVersion string  `json:"ip_version"`
	IP        string  `json:"ip"`
	ASN       string  `json:"asn"`
	ASOrg     string  `json:"as_org"`
	Country   string  `json:"country"`
	City      string  `json:"city"`
	IPType    string  `json:"ip_type"`
	Native    string  `json:"native"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type UnlockResultItem struct {
	Platform string `json:"platform"`
	Status   string `json:"status"`
	Region   string `json:"region"`
}

type BackRouteResultItem struct {
	City    string `json:"city"`
	Telecom string `json:"telecom"`
	Unicom  string `json:"unicom"`
	Mobile  string `json:"mobile"`
}

type SNIResultItem struct {
	Host         string  `json:"host"`
	Status       string  `json:"status"`
	TLSVersion   string  `json:"tls_version"`
	ALPN         string  `json:"alpn"`
	HTTPStatus   int     `json:"http_status"`
	RedirectHost string  `json:"redirect_host"`
	CDN          string  `json:"cdn"`
	Notes        string  `json:"notes"`
	RTTMS        float64 `json:"rtt_ms"`
}

type WarpResultItem struct {
	AccountID int64   `json:"account_id"`
	Status    string  `json:"status"`
	WarpMode  string  `json:"warp_mode"`
	ExitIP    string  `json:"exit_ip"`
	Loc       string  `json:"loc"`
	Colo      string  `json:"colo"`
	RTTMS     float64 `json:"rtt_ms"`
	Error     string  `json:"error"`
}

// DetectionItem is one type-specific snapshot serialized by the agent; the
// panel decodes items according to the run type.
type DetectionItem = json.RawMessage

type DetectionResultRequest struct {
	RunID      int64           `json:"run_id"`
	Type       string          `json:"type"`
	OK         bool            `json:"ok"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt time.Time       `json:"finished_at"`
	Results    []DetectionItem `json:"results,omitempty"`
}

type DetectionResultAck struct {
	Accepted bool   `json:"accepted"`
	RunState string `json:"run_state"`
}

func (c *Client) Live(ctx context.Context, report agentstate.LiveReport) (agentstate.LiveCommands, error) {
	var out agentstate.LiveCommands
	err := c.do(ctx, http.MethodPost, "/api/agent/live", nil, report, &out)
	return out, err
}

func (c *Client) Heartbeat(ctx context.Context, req HeartbeatRequest) (*HeartbeatResponse, error) {
	var out HeartbeatResponse
	if err := c.do(ctx, http.MethodPost, "/api/agent/heartbeat", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (client *Client) DownloadUpdate(ctx context.Context, taskID string) (io.ReadCloser, error) {
	if client.key == "" || !agentupdate.ValidTaskID(taskID) {
		return nil, errors.New("invalid agent update request")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.base+"/api/agent/update/"+taskID, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+client.key)
	request.Header.Set("Accept-Encoding", "identity")
	download := &http.Client{
		Transport:     client.hc.Transport,
		Timeout:       3 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := download.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != "" {
		response.Body.Close()
		return nil, errors.New("unexpected update response")
	}
	return response.Body, nil
}

func (c *Client) Config(ctx context.Context, appliedRevision int64) (*ConfigResponse, error) {
	return c.config(ctx, appliedRevision, nil)
}

// ConfigWithGeneration also checks the panel's restore generation. An empty
// generation identifies a configuration applied before the first restore.
func (c *Client) ConfigWithGeneration(ctx context.Context, appliedRevision int64, generation string) (*ConfigResponse, error) {
	return c.config(ctx, appliedRevision, &generation)
}

func (c *Client) config(ctx context.Context, appliedRevision int64, generation *string) (*ConfigResponse, error) {
	q := url.Values{}
	if appliedRevision > 0 {
		q.Set("version", strconv.FormatInt(appliedRevision, 10))
		if generation != nil {
			q.Set("generation", *generation)
		}
	}
	var out ConfigResponse
	if err := c.do(ctx, http.MethodGet, "/api/agent/config", q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Traffic(ctx context.Context, batch TrafficBatch) (*TrafficAck, error) {
	var out TrafficAck
	if err := c.do(ctx, http.MethodPost, "/api/agent/traffic", nil, batch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Devices(ctx context.Context, batch DeviceBatch) (*DeviceAck, error) {
	var out DeviceAck
	if err := c.do(ctx, http.MethodPost, "/api/agent/devices", nil, batch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Visits(ctx context.Context, batch VisitBatch) (*VisitAck, error) {
	var out VisitAck
	if err := c.do(ctx, http.MethodPost, "/api/agent/visits", nil, batch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetectionPending(ctx context.Context) (*DetectionPendingResponse, error) {
	var out DetectionPendingResponse
	if err := c.do(ctx, http.MethodGet, "/api/agent/detections/pending", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DetectionResults(ctx context.Context, req DetectionResultRequest) (*DetectionResultAck, error) {
	var out DetectionResultAck
	if err := c.do(ctx, http.MethodPost, "/api/agent/detection-results", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UncertainError wraps a definitive rejection (4xx) that arrived only after
// an earlier attempt of the same request failed in a way that leaves its
// submission unknown (lost ACK, transport failure, timeout, 5xx). The panel
// may already have committed the payload under the same sequence, so a
// caller that would react to the rejection by changing the request — e.g.
// resequencing a batch to split it after a proxy 413 — must first find out.
// errors.As still reaches the wrapped *APIError.
type UncertainError struct {
	Err error
}

func (e *UncertainError) Error() string { return e.Err.Error() }

func (e *UncertainError) Unwrap() error { return e.Err }

func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body []byte
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = buf
	}
	full := c.base + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}

	var lastErr error
	// Set once an attempt failed retryably: such failures (transport errors,
	// 408/429, 5xx, undecodable 2xx) all mean the request may have been
	// processed before the failure, so the submission state is unknown.
	uncertain := false
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		if attempt > 1 {
			delay := c.backoffDelay(attempt - 1)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		err := c.attempt(ctx, method, full, body, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if !Retryable(err) {
			// A definitive rejection after an unknown-outcome attempt says
			// nothing about whether the panel stored that attempt.
			if uncertain {
				return &UncertainError{Err: err}
			}
			return err
		}
		uncertain = true
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("giving up after %d attempts: %w", c.maxAttempts, lastErr)
}

func (c *Client) attempt(ctx context.Context, method, full string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<22))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode, Code: "unknown", Message: compactErrorBody(data)}
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &envelope) == nil && envelope.Error.Code != "" {
			apiErr.Code = envelope.Error.Code
			apiErr.Message = envelope.Error.Message
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// maxErrorBodyBytes bounds the raw (non-envelope) error body carried in an
// APIError so an upstream HTML error page cannot flood logs.
const maxErrorBodyBytes = 512

// compactErrorBody flattens whitespace and truncates a raw error response
// body before it enters an APIError message.
func compactErrorBody(data []byte) string {
	s := strings.Join(strings.Fields(string(data)), " ")
	if len(s) <= maxErrorBodyBytes {
		return s
	}
	end := maxErrorBodyBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func (c *Client) backoffDelay(failedAttempts int) time.Duration {
	delay := c.baseDelay << (failedAttempts - 1)
	if delay > c.maxDelay || delay <= 0 {
		delay = c.maxDelay
	}
	jitter := 0
	if c.randomize != nil {
		jitter = c.randomize(int(c.baseDelay) + 1)
	}
	return delay + time.Duration(jitter)
}

// Retryable reports whether err is worth retrying. Permanent client errors
// (4xx other than 408/429) return false, so callers must not freeze a batch
// on them forever.
func Retryable(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable()
	}
	return true
}
