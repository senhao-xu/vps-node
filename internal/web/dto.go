package web

import (
	"encoding/json"
	"strings"
	"time"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/repo"
)

func rfc3339(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func rfc3339Ptr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := rfc3339(*t)
	return &s
}

func rfc3339UnixPtr(t time.Time) *string {
	if t.IsZero() || t.Unix() == 0 {
		return nil
	}
	s := rfc3339(t)
	return &s
}

type userDTO struct {
	ID               int64   `json:"id"`
	UUID             string  `json:"uuid"`
	Username         string  `json:"username"`
	Status           string  `json:"status"`
	TransferEnable   int64   `json:"transfer_enable"`
	U                int64   `json:"u"`
	D                int64   `json:"d"`
	UsedBytes        int64   `json:"used_bytes"`
	SpeedLimit       int64   `json:"speed_limit"`
	DeviceLimit      int64   `json:"device_limit"`
	OnlineCount      int64   `json:"online_count"`
	LastOnlineAt     *string `json:"last_online_at"`
	StartedAt        *string `json:"started_at"`
	ExpiresAt        *string `json:"expires_at"`
	TrafficResetMode string  `json:"traffic_reset_mode"`
	NextResetAt      *string `json:"next_reset_at"`
	LastResetAt      *string `json:"last_reset_at"`
	ResetCount       int64   `json:"reset_count"`
	NodeCount        int64   `json:"node_count"`
	GroupIDs         []int64 `json:"group_ids"`
	TrafficSource    string  `json:"traffic_source"`
	CreatedAt        string  `json:"created_at"`
}

type userDetailDTO struct {
	userDTO
	RemainingBytes int64   `json:"remaining_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

func toUserDTO(u repo.User, nodeCount int64) userDTO {
	return userDTO{
		ID:               u.ID,
		UUID:             u.UUID,
		Username:         u.Username,
		Status:           u.EffectiveStatus(time.Now()),
		TransferEnable:   u.TransferEnable,
		U:                u.U,
		D:                u.D,
		UsedBytes:        u.UsedBytes(),
		SpeedLimit:       u.SpeedLimit,
		DeviceLimit:      u.DeviceLimit,
		OnlineCount:      u.OnlineCount,
		LastOnlineAt:     rfc3339Ptr(u.LastOnlineAt),
		StartedAt:        rfc3339Ptr(u.StartedAt),
		ExpiresAt:        rfc3339Ptr(u.ExpiresAt),
		TrafficResetMode: u.TrafficResetMode,
		NextResetAt:      rfc3339Ptr(u.NextResetAt),
		LastResetAt:      rfc3339Ptr(u.LastResetAt),
		ResetCount:       u.ResetCount,
		NodeCount:        nodeCount,
		GroupIDs:         []int64{},
		TrafficSource:    u.TrafficSource,
		CreatedAt:        rfc3339(u.CreatedAt),
	}
}

func toUserDetailDTO(u repo.User, nodeCount int64) userDetailDTO {
	used := u.UsedBytes()
	var remaining int64
	if u.TransferEnable > 0 {
		remaining = u.TransferEnable - used
		if remaining < 0 {
			remaining = 0
		}
	}
	return userDetailDTO{
		userDTO:        toUserDTO(u, nodeCount),
		RemainingBytes: remaining,
		UsedPercent:    roundPercent(used, u.TransferEnable),
	}
}

type nodeRefDTO struct {
	HopBackend   string                 `json:"hy2_backend,omitempty"`
	HopStatus    *agentclient.HopStatus `json:"hy2_status,omitempty"`
	ID           int64                  `json:"id"`
	Name         string                 `json:"name"`
	IP           string                 `json:"ip"`
	IPv6         string                 `json:"ipv6"`
	ObservedIP   string                 `json:"observed_ip"`
	ObservedIPv6 string                 `json:"observed_ipv6"`
}

type chainRefDTO struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	ServerName string `json:"server_name"`
}

type nodeDTO struct {
	Health      *nodeHealth `json:"health,omitempty"`
	ID          int64       `json:"id"`
	ServerID    int64       `json:"server_id"`
	Address     string      `json:"address"`
	IPv6Enabled bool        `json:"ipv6_enabled"`
	IPv6Address string      `json:"ipv6_address"`
	Name        string      `json:"name"`
	Protocol    string      `json:"protocol"`
	SNI         string      `json:"sni"`
	Port        int         `json:"port"`
	Rate        float64     `json:"rate"`
	Tags        []string    `json:"tags"`
	Status      string      `json:"status"`
	Server      nodeRefDTO  `json:"server"`
	// ServerStatus is the server's effective status (active/disabled/offline)
	// computed at query time; empty when the caller has no server context.
	ServerStatus string `json:"server_status,omitempty"`
	// RoutingRuleset identifies the effective traffic-split policy of the
	// node (first enabled ruleset in position order containing it); nil when
	// the node routes directly. Display-only.
	RoutingRuleset *routingRulesetRefDTO `json:"routing_ruleset,omitempty"`
	CreatedAt      string                `json:"created_at"`
}

// routingRulesetRefDTO is the display reference for a node's effective policy.
type routingRulesetRefDTO struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type nodeDetailDTO struct {
	nodeDTO
	UserCount   int64           `json:"user_count"`
	OnlineUsers int64           `json:"online_users"`
	Server      nodeRefDTO      `json:"server"`
	Settings    json.RawMessage `json:"settings"`
}

// nodeShareDTO is the per-node share preview for one user: the share link(s)
// (primary plus the IPv6 variant when enabled) built with that user's
// credentials. Authorized reports whether the user is currently authorized on
// the node, so the UI can warn about a link that would not connect.
type nodeShareDTO struct {
	NodeID     int64    `json:"node_id"`
	UserID     int64    `json:"user_id"`
	Authorized bool     `json:"authorized"`
	Links      []string `json:"links"`
}

func toNodeDTO(n repo.Node) nodeDTO {
	return nodeDTO{
		ID:          n.ID,
		ServerID:    n.ServerID,
		Address:     n.Address,
		IPv6Enabled: n.IPv6Enabled,
		IPv6Address: n.IPv6Address,
		Name:        n.Name,
		Protocol:    n.Protocol,
		SNI:         n.SNI,
		Port:        n.Port,
		Rate:        n.Rate,
		Tags:        nodeTags(n.Tags),
		Status:      n.Status,
		Server:      nodeRefDTO{ID: n.ServerID, Name: n.ServerName, IP: n.ServerIP, IPv6: n.ServerIPv6, ObservedIP: n.ServerObservedIP, ObservedIPv6: n.ServerObservedIPv6},
		RoutingRuleset: func() *routingRulesetRefDTO {
			if n.RoutingRulesetID == 0 {
				return nil
			}
			return &routingRulesetRefDTO{ID: n.RoutingRulesetID, Name: n.RoutingRulesetName, Enabled: n.RoutingRulesetEnabled}
		}(),
		CreatedAt: rfc3339(n.CreatedAt),
	}
}

func nodeTags(raw string) []string {
	tags := []string{}
	if raw == "" {
		return tags
	}
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		return []string{}
	}
	return tags
}

type agentInfoDTO struct {
	ID          int64   `json:"id"`
	Version     string  `json:"version"`
	LastSeenAt  *string `json:"last_seen_at"`
	ConnectedAt *string `json:"connected_at"`
}

type serverDTO struct {
	AgentStopped         bool                   `json:"agent_stopped"`
	Activity             *agentstate.Activity   `json:"activity,omitempty"`
	HopBackend           string                 `json:"hy2_backend,omitempty"`
	HopStatus            *agentclient.HopStatus `json:"hy2_status,omitempty"`
	ID                   int64                  `json:"id"`
	Name                 string                 `json:"name"`
	Notes                string                 `json:"notes"`
	PublicVisible        bool                   `json:"public_visible"`
	OfflineNotify        bool                   `json:"offline_notify"`
	IPv6                 string                 `json:"ipv6"`
	ObservedIP           string                 `json:"observed_ip"`
	ObservedIPv6         string                 `json:"observed_ipv6"`
	TrafficAccounting    string                 `json:"traffic_accounting"`
	TrafficResetDay      int                    `json:"traffic_reset_day"`
	BillingCycle         string                 `json:"billing_cycle"`
	MonthlyUploadBytes   int64                  `json:"monthly_upload_bytes"`
	MonthlyDownloadBytes int64                  `json:"monthly_download_bytes"`
	MonthlyUsedBytes     int64                  `json:"monthly_used_bytes"`
	Status               string                 `json:"status"`
	CPUPercent           float64                `json:"cpu_percent"`
	MemoryPercent        float64                `json:"memory_percent"`
	DiskPercent          float64                `json:"disk_percent"`
	UptimeSeconds        int64                  `json:"uptime_seconds"`
	AgentVersion         string                 `json:"agent_version"`
	// PanelVersion is the serving panel's build version; "dev"/empty means unknown.
	PanelVersion string `json:"panel_version"`
	// AgentOutdated is true when the Agent runs other Agent code than this
	// panel build (by Agent code digest; Agents without one are compared by
	// build version). It is false for a panel without a build version and
	// until the Agent's first heartbeat in this panel process.
	AgentOutdated     bool    `json:"agent_outdated"`
	LastSeenAt        *string `json:"last_seen_at"`
	LastApplyError    string  `json:"last_apply_error"`
	NodeCount         int64   `json:"node_count"`
	OnlineUsers       int64   `json:"online_users"`
	CreatedAt         string  `json:"created_at"`
	IP                string  `json:"ip"`
	Region            string  `json:"region"`
	PriceCents        int64   `json:"price_cents"`
	PriceCurrency     string  `json:"price_currency"`
	TrafficLimitBytes int64   `json:"traffic_limit_bytes"`
	TrafficUsedBytes  int64   `json:"traffic_used_bytes"`
	ExpiresAt         *string `json:"expires_at"`
	SortOrder         int64   `json:"sort_order"`

	AgentUpdate *agentUpdateDTO `json:"agent_update,omitempty"`

	Revision                 int64  `json:"revision"`
	AppliedRevision          *int64 `json:"applied_revision"`
	ConfigGenerationMismatch bool   `json:"config_generation_mismatch"`
	LastSyncAt               int64  `json:"last_sync_at"`
	LastSyncError            string `json:"last_sync_error"`
	ConfigStatus             string `json:"config_status"`
}

type serverCreateDTO struct {
	serverDTO
	AgentKey string `json:"agent_key"`
}

type serverDetailDTO struct {
	HopRules []agentclient.HopRule `json:"hy2_rules,omitempty"`
	serverDTO
	Agent *agentInfoDTO `json:"agent"`
	Nodes []nodeDTO     `json:"nodes"`
	// PublicIPRefreshedAt is when the agent last reported a completed
	// on-demand public IP refresh in this panel process; nil until then.
	PublicIPRefreshedAt *string `json:"public_ip_refreshed_at"`
}

func toServerDTO(s repo.Server, nodeCount, onlineUsers int64) serverDTO {
	return serverDTO{
		HopBackend:        s.HopBackend,
		ID:                s.ID,
		Name:              s.Name,
		Notes:             s.Notes,
		PublicVisible:     s.PublicVisible,
		OfflineNotify:     s.OfflineNotify,
		IPv6:              s.IPv6,
		ObservedIP:        s.ObservedIP,
		ObservedIPv6:      s.ObservedIPv6,
		TrafficAccounting: s.TrafficAccounting,
		TrafficResetDay:   s.TrafficResetDay,
		BillingCycle:      s.BillingCycle,
		IP:                s.IP,
		Region:            s.Region,
		PriceCents:        s.PriceCents,
		PriceCurrency:     s.PriceCurrency,
		TrafficLimitBytes: s.TrafficLimitBytes,
		TrafficUsedBytes:  s.TrafficUsedBytes,
		ExpiresAt:         rfc3339Ptr(s.ExpiresAt),
		SortOrder:         s.SortOrder,
		Status:            s.Status,
		CPUPercent:        s.CPUPercent,
		MemoryPercent:     s.MemoryPercent,
		DiskPercent:       s.DiskPercent,
		UptimeSeconds:     s.UptimeSeconds,
		AgentVersion:      s.AgentVersion,
		LastSeenAt:        rfc3339Ptr(s.LastSeenAt),
		LastApplyError:    s.LastApplyError,
		NodeCount:         nodeCount,
		OnlineUsers:       onlineUsers,
		CreatedAt:         rfc3339(s.CreatedAt),
	}
}

type deviceDTO struct {
	NodeID     int64  `json:"node_id"`
	ServerID   int64  `json:"server_id"`
	IP         string `json:"ip"`
	Online     int    `json:"online"`
	LastSeenAt string `json:"last_seen_at"`
}

func toDeviceDTO(d repo.OnlineDevice) deviceDTO {
	return deviceDTO{
		NodeID:     d.NodeID,
		ServerID:   d.ServerID,
		IP:         d.IP,
		Online:     d.Online,
		LastSeenAt: rfc3339(d.LastSeenAt),
	}
}

type trafficBucketDTO struct {
	BucketStart   string `json:"bucket_start"`
	UploadBytes   int64  `json:"upload_bytes"`
	DownloadBytes int64  `json:"download_bytes"`
}

type trafficSeriesDTO struct {
	TotalUploadBytes   int64              `json:"total_upload_bytes"`
	TotalDownloadBytes int64              `json:"total_download_bytes"`
	Series             []trafficBucketDTO `json:"series"`
}

type dashboardDTO struct {
	UsersTotal         int64 `json:"users_total"`
	UsersOnline        int64 `json:"users_online"`
	ServersTotal       int64 `json:"servers_total"`
	ServersOnline      int64 `json:"servers_online"`
	ServersOffline     int64 `json:"servers_offline"`
	ServersDisabled    int64 `json:"servers_disabled"`
	ServersPending     int64 `json:"servers_pending"`
	NodesOnline        int64 `json:"nodes_online"`
	ConnectionsCurrent int   `json:"connections_current"`
	NodesTotal         int64 `json:"nodes_total"`
	GroupsTotal        int64 `json:"groups_total"`
	TrafficTodayBytes  int64 `json:"traffic_today_bytes"`
	DevicesCurrent     int64 `json:"devices_current"`
}

type dashboardUserNodeTrafficDTO struct {
	NodeID        int64  `json:"node_id"`
	NodeName      string `json:"node_name"`
	ServerID      int64  `json:"server_id"`
	ServerName    string `json:"server_name"`
	UploadBytes   int64  `json:"upload_bytes"`
	DownloadBytes int64  `json:"download_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
}

type dashboardUserTrafficItemDTO struct {
	UserID         int64                         `json:"user_id"`
	Username       string                        `json:"username"`
	Status         string                        `json:"status"`
	TransferEnable int64                         `json:"transfer_enable"`
	UploadBytes    int64                         `json:"upload_bytes"`
	DownloadBytes  int64                         `json:"download_bytes"`
	TotalBytes     int64                         `json:"total_bytes"`
	Nodes          []dashboardUserNodeTrafficDTO `json:"nodes"`
}

type dashboardUserTrafficDTO struct {
	Range string                        `json:"range"`
	Items []dashboardUserTrafficItemDTO `json:"items"`
}

type visitDTO struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	Username   string `json:"username"`
	NodeID     int64  `json:"node_id"`
	NodeName   string `json:"node_name"`
	ServerID   int64  `json:"server_id"`
	ServerName string `json:"server_name"`
	DestHost   string `json:"dest_host"`
	DestPort   int    `json:"dest_port"`
	Network    string `json:"network"`
	ClientIP   string `json:"client_ip"`
	Upload     int64  `json:"upload"`
	Download   int64  `json:"download"`
	CreatedAt  string `json:"created_at"`
	Service    string `json:"service,omitempty"`
	ServiceKey string `json:"service_key,omitempty"`
}

func toVisitDTO(v repo.VisitRecord) visitDTO {
	return visitDTO{
		ID:         v.ID,
		UserID:     v.UserID,
		Username:   v.Username,
		NodeID:     v.NodeID,
		NodeName:   v.NodeName,
		ServerID:   v.ServerID,
		ServerName: v.ServerName,
		DestHost:   v.DestHost,
		DestPort:   v.DestPort,
		Network:    v.Network,
		ClientIP:   v.ClientIP,
		Upload:     v.Upload,
		Download:   v.Download,
		CreatedAt:  rfc3339(v.CreatedAt),
	}
}

type topHostDTO struct {
	DestHost string `json:"dest_host"`
	Hits     int64  `json:"hits"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	// Total is upload+download bytes and is always present; the metric query
	// parameter only changes the ranking.
	Total int64 `json:"total"`
	// Service, ServiceKey and Hosts are set only on a row that merges the IPs
	// of one known service; DestHost is then the placeholder "service:<key>".
	Service    string   `json:"service,omitempty"`
	ServiceKey string   `json:"service_key,omitempty"`
	Hosts      []string `json:"hosts,omitempty"`
}

type settingsDTO struct {
	PublicStatus                bool       `json:"public_status"`
	RetentionAggregateDays      int        `json:"retention_aggregate_days"`
	RetentionVisitDays          int        `json:"retention_visit_days"`
	RetentionVisitAggregateDays int        `json:"retention_visit_aggregate_days"`
	CollectionVisits            bool       `json:"collection_visits"`
	ServerOfflineAfterSeconds   int        `json:"server_offline_after_seconds"`
	OfflineNotificationChannel  string     `json:"offline_notification_channel"`
	AlertRules                  alertRules `json:"alert_rules"`
	SubscribeURLs               string     `json:"subscribe_urls"`
	SubscribePath               string     `json:"subscribe_path"`
	SubscribeName               string     `json:"subscribe_name"`
	ClashMetaTemplate           string     `json:"clash_meta_template"`
	SingBoxTemplate             string     `json:"sing_box_template"`
}

type detectionRunDTO struct {
	ID          int64           `json:"id"`
	Type        string          `json:"type"`
	State       string          `json:"state"`
	Error       string          `json:"error"`
	Params      json.RawMessage `json:"params,omitempty"`
	RequestedAt *string         `json:"requested_at"`
	StartedAt   *string         `json:"started_at"`
	FinishedAt  *string         `json:"finished_at"`
}

func toDetectionRunDTO(run repo.DetectionRun) detectionRunDTO {
	dto := detectionRunDTO{
		ID:          run.ID,
		Type:        run.Type,
		State:       run.State,
		Error:       run.Error,
		RequestedAt: rfc3339Ptr(&run.RequestedAt),
		StartedAt:   rfc3339UnixPtr(run.StartedAt),
		FinishedAt:  rfc3339UnixPtr(run.FinishedAt),
	}
	if raw := strings.TrimSpace(run.ParamsJSON); raw != "" {
		dto.Params = json.RawMessage(raw)
	}
	return dto
}

type ipDetectionDTO struct {
	Source     string  `json:"source"`
	IP         string  `json:"ip"`
	ASN        string  `json:"asn"`
	ASOrg      string  `json:"as_org"`
	Country    string  `json:"country"`
	City       string  `json:"city"`
	IPType     string  `json:"ip_type"`
	Native     string  `json:"native"`
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	DetectedAt string  `json:"detected_at"`
}

func toIPDetectionDTO(res repo.IPDetectionResult) ipDetectionDTO {
	return ipDetectionDTO{
		Source:     res.Source,
		IP:         res.IP,
		ASN:        res.ASN,
		ASOrg:      res.ASOrg,
		Country:    res.Country,
		City:       res.City,
		IPType:     res.IPType,
		Native:     res.Native,
		Latitude:   res.Latitude,
		Longitude:  res.Longitude,
		DetectedAt: rfc3339(res.DetectedAt),
	}
}

type unlockDetectionDTO struct {
	Platform   string  `json:"platform"`
	Status     string  `json:"status"`
	Region     string  `json:"region"`
	DetectedAt *string `json:"detected_at"`
}

func toUnlockDetectionDTO(res repo.UnlockResult) unlockDetectionDTO {
	return unlockDetectionDTO{
		Platform:   res.Platform,
		Status:     res.Status,
		Region:     res.Region,
		DetectedAt: rfc3339UnixPtr(res.DetectedAt),
	}
}

type backRouteDetectionDTO struct {
	City       string `json:"city"`
	Telecom    string `json:"telecom"`
	Unicom     string `json:"unicom"`
	Mobile     string `json:"mobile"`
	DetectedAt string `json:"detected_at"`
}

func toBackRouteDetectionDTO(res repo.BackRouteResult) backRouteDetectionDTO {
	return backRouteDetectionDTO{
		City:       res.City,
		Telecom:    res.Telecom,
		Unicom:     res.Unicom,
		Mobile:     res.Mobile,
		DetectedAt: rfc3339(res.DetectedAt),
	}
}

type sniDetectionDTO struct {
	Host         string  `json:"host"`
	Status       string  `json:"status"`
	TLSVersion   string  `json:"tls_version"`
	ALPN         string  `json:"alpn"`
	HTTPStatus   int     `json:"http_status"`
	RedirectHost string  `json:"redirect_host"`
	CDN          string  `json:"cdn"`
	Notes        string  `json:"notes"`
	RTTMS        float64 `json:"rtt_ms"`
	DetectedAt   *string `json:"detected_at"`
}

func toSNIDetectionDTO(res repo.SNIResult) sniDetectionDTO {
	return sniDetectionDTO{
		Host:         res.Host,
		Status:       res.Status,
		TLSVersion:   res.TLSVersion,
		ALPN:         res.ALPN,
		HTTPStatus:   res.HTTPStatus,
		RedirectHost: res.RedirectHost,
		CDN:          res.CDN,
		Notes:        res.Notes,
		RTTMS:        res.RTTMS,
		DetectedAt:   rfc3339UnixPtr(res.DetectedAt),
	}
}

type detectionsDTO struct {
	Epoch     int64                   `json:"epoch"`
	Runs      []detectionRunDTO       `json:"runs"`
	IP        []ipDetectionDTO        `json:"ip"`
	Unlock    []unlockDetectionDTO    `json:"unlock"`
	BackRoute []backRouteDetectionDTO `json:"back_route"`
	SNI       []sniDetectionDTO       `json:"sni"`
}
