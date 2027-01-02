package repo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Node struct {
	ID                 int64
	ServerID           int64
	Address            string
	IPv6Enabled        bool
	IPv6Address        string
	Name               string
	Protocol           string
	Port               int
	ProtocolSettings   string
	SNI                string
	Rate               float64
	Tags               string
	SecretEnc          []byte
	Status             string
	ServerName         string
	ServerIP           string
	ServerIPv6         string
	ServerObservedIP   string
	ServerObservedIPv6 string
	// ServerStatus / ServerLastSeenAt are populated by the WithServerName
	// queries so callers can derive the server's effective online status.
	ServerStatus     string
	ServerLastSeenAt *time.Time
	// RoutingRulesetID/Name/Enabled are display-only, filled by the web layer
	// with the node's effective routing ruleset (first enabled ruleset in
	// position order containing it); plain selects leave them zero.
	RoutingRulesetID      int64
	RoutingRulesetName    string
	RoutingRulesetEnabled bool
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type NodeFilter struct {
	ServerID int64
	Protocol string
	Status   string
	Query    string
	Page     int
	PageSize int
}

type NewNode struct {
	ServerID         int64
	Address          string
	IPv6Enabled      bool
	IPv6Address      string
	Name             string
	Protocol         string
	Port             int
	ProtocolSettings string
	Rate             float64
	Tags             string
	SecretEnc        []byte
	Status           string
}

const (
	NodeStatusActive   = "active"
	NodeStatusDisabled = "disabled"

	// MaxNodeRate bounds the per-node traffic multiplier. scaleBytes
	// saturates a single record at MaxInt64, so an unbounded rate turns one
	// ordinary batch into an overflow of every byte counter it touches.
	MaxNodeRate = 1000

	ProtocolShadowsocks = "shadowsocks"
	ProtocolVLESS       = "vless"
	ProtocolTrojan      = "trojan"
	ProtocolVMess       = "vmess"
	ProtocolNaive       = "naive"
	ProtocolHysteria2   = "hysteria2"
	ProtocolAnyTLS      = "anytls"
	ProtocolSocks       = "socks"
	ProtocolHTTP        = "http"
	ProtocolSnell       = "snell"
)

const nodeSelectColumns = `SELECT n.id, n.server_id, n.address, n.ipv6_enabled, n.ipv6_address,
    n.name, n.protocol, n.port, n.protocol_settings,
    CASE
        WHEN NOT json_valid(n.protocol_settings) THEN ''
        WHEN n.protocol = 'vless' THEN CASE json_extract(n.protocol_settings, '$.tls')
            WHEN 0 THEN ''
            WHEN 1 THEN COALESCE(json_extract(n.protocol_settings, '$.tls_settings.server_name'), '')
            ELSE COALESCE(json_extract(n.protocol_settings, '$.reality_settings.server_name'), '')
        END
        ELSE COALESCE(json_extract(n.protocol_settings, '$.tls.server_name'), '')
    END,
    n.rate, n.tags, n.secret_enc, n.status, n.created_at, n.updated_at`

const nodeSelect = nodeSelectColumns + ` FROM nodes n`

const nodeSelectWithServer = nodeSelectColumns + `, s.name, s.status, s.last_seen_at, s.ip, s.ipv6, s.observed_ip, s.observed_ipv6
    FROM nodes n JOIN servers s ON s.id = n.server_id`

func insertNodeExec(ctx context.Context, q execer, n NewNode) (int64, error) {
	if n.Status == "" {
		n.Status = NodeStatusActive
	}
	if n.ProtocolSettings == "" {
		n.ProtocolSettings = "{}"
	}
	if n.Rate == 0 {
		n.Rate = 1
	}
	if n.Tags == "" {
		n.Tags = "[]"
	}
	settings, err := prepareHopRange(ctx, q, n.ServerID, 0, n.Protocol, n.Port, n.ProtocolSettings, n.Status)
	if err != nil {
		return 0, err
	}
	n.ProtocolSettings = settings
	now := nowUnix()
	res, err := q.ExecContext(ctx,
		`INSERT INTO nodes (server_id, address, ipv6_enabled, ipv6_address, name, protocol, port, protocol_settings, rate, tags, secret_enc, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ServerID, n.Address, ipv6EnabledInt(n.IPv6Enabled), n.IPv6Address, n.Name, n.Protocol, n.Port, n.ProtocolSettings, n.Rate, n.Tags, n.SecretEnc, n.Status, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

// CreateNode inserts a node in one transaction without bumping server
// revisions. CreateNodeAndBump is the revision-signalling variant with the
// same signature.
func (r *Repo) CreateNode(ctx context.Context, n NewNode) (int64, error) {
	var id int64
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		var err error
		id, err = insertNodeExec(ctx, tx, n)
		return err
	})
	if err != nil {
		return 0, err
	}
	BumpContentEpoch()
	return id, nil
}

func getNodeExec(ctx context.Context, q execer, id int64) (Node, error) {
	row := q.QueryRowContext(ctx, nodeSelect+` WHERE id = ?`, id)
	return scanNode(row.Scan)
}

func (r *Repo) GetNode(ctx context.Context, id int64) (Node, error) {
	row := r.DB.QueryRowContext(ctx, nodeSelect+` WHERE id = ?`, id)
	return scanNode(row.Scan)
}

func (r *Repo) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := r.DB.QueryContext(ctx, nodeSelect+` ORDER BY server_id, port`)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectNodes(rows)
}

func (r *Repo) ListNodesPage(ctx context.Context, f NodeFilter) ([]Node, int64, error) {
	where := []string{"1 = 1"}
	args := []any{}
	if f.ServerID > 0 {
		where = append(where, "n.server_id = ?")
		args = append(args, f.ServerID)
	}
	if f.Protocol != "" {
		where = append(where, "n.protocol = ?")
		args = append(args, f.Protocol)
	}
	if f.Status != "" {
		where = append(where, "n.status = ?")
		args = append(args, f.Status)
	}
	if f.Query != "" {
		where = append(where, `n.name LIKE '%' || ? || '%' ESCAPE '\'`)
		args = append(args, escapeLike(f.Query))
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM nodes n JOIN servers s ON s.id = n.server_id WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}
	page, size := normalizePage(f.Page, f.PageSize)
	rows, err := r.DB.QueryContext(ctx,
		nodeSelectWithServer+` WHERE `+whereSQL+` ORDER BY n.server_id, n.port LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	nodes, err := collectNodesWithServerName(rows)
	if err != nil {
		return nil, 0, err
	}
	return nodes, total, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLike(s string) string {
	return likeEscaper.Replace(s)
}

func (r *Repo) ListNodesByServer(ctx context.Context, serverID int64) ([]Node, error) {
	rows, err := r.DB.QueryContext(ctx, nodeSelectWithServer+` WHERE n.server_id = ? ORDER BY n.port`, serverID)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectNodesWithServerName(rows)
}

func (r *Repo) ListNodesByIDs(ctx context.Context, ids []int64) ([]Node, error) {
	if len(ids) == 0 {
		return []Node{}, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := r.DB.QueryContext(ctx, nodeSelectWithServer+` WHERE n.id IN (`+placeholders+`) ORDER BY n.id`, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	return collectNodesWithServerName(rows)
}

func (r *Repo) UpdateNodeSpec(ctx context.Context, id int64, address, name, ipv6Address string, ipv6Enabled bool, port int, settings string, secretEnc []byte, rate float64, tags string) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE nodes SET address = ?, ipv6_enabled = ?, ipv6_address = ?, name = ?, port = ?, protocol_settings = ?, secret_enc = ?, rate = ?, tags = ?, updated_at = ? WHERE id = ?`,
		address, ipv6EnabledInt(ipv6Enabled), ipv6Address, name, port, settings, secretEnc, rate, tags, nowUnix(), id)
	if err != nil {
		return mapErr(err)
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) SetNodeStatus(ctx context.Context, id int64, status string) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE nodes SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
	if err != nil {
		return mapErr(err)
	}
	BumpContentEpoch()
	return nil
}

func (r *Repo) DeleteNode(ctx context.Context, id int64) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	if err != nil {
		return mapErr(err)
	}
	BumpContentEpoch()
	return nil
}

// ErrChainCycle is returned when routing rules would close a loop
// (A routes to B while B routes back to A, any depth).
var ErrChainCycle = errors.New("node chain would form a cycle")

func collectNodes(rows *sql.Rows) ([]Node, error) {
	defer rows.Close()
	nodes := []Node{}
	for rows.Next() {
		n, err := scanNode(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func collectNodesWithServerName(rows *sql.Rows) ([]Node, error) {
	defer rows.Close()
	nodes := []Node{}
	for rows.Next() {
		n, err := scanNodeWithServerName(rows.Scan)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func ipv6EnabledInt(enabled bool) int {
	if enabled {
		return 1
	}
	return 0
}

func scanNode(scan func(dest ...any) error) (Node, error) {
	var n Node
	var secretEnc []byte
	var createdAt, updatedAt int64
	var ipv6Enabled int
	err := scan(&n.ID, &n.ServerID, &n.Address, &ipv6Enabled, &n.IPv6Address, &n.Name, &n.Protocol, &n.Port, &n.ProtocolSettings, &n.SNI, &n.Rate, &n.Tags, &secretEnc, &n.Status, &createdAt, &updatedAt)
	if err != nil {
		return Node{}, mapErr(err)
	}
	n.IPv6Enabled = ipv6Enabled != 0
	n.SecretEnc = secretEnc
	n.CreatedAt = toTime(createdAt)
	n.UpdatedAt = toTime(updatedAt)
	return n, nil
}

func scanNodeWithServerName(scan func(dest ...any) error) (Node, error) {
	var n Node
	var secretEnc []byte
	var createdAt, updatedAt int64
	var ipv6Enabled int
	var serverLastSeenAt sql.NullInt64
	err := scan(&n.ID, &n.ServerID, &n.Address, &ipv6Enabled, &n.IPv6Address, &n.Name, &n.Protocol, &n.Port, &n.ProtocolSettings, &n.SNI, &n.Rate, &n.Tags, &secretEnc, &n.Status, &createdAt, &updatedAt, &n.ServerName, &n.ServerStatus, &serverLastSeenAt, &n.ServerIP, &n.ServerIPv6, &n.ServerObservedIP, &n.ServerObservedIPv6)
	if err != nil {
		return Node{}, mapErr(err)
	}
	n.IPv6Enabled = ipv6Enabled != 0
	n.SecretEnc = secretEnc
	n.ServerLastSeenAt = toTimePtr(serverLastSeenAt)
	n.CreatedAt = toTime(createdAt)
	n.UpdatedAt = toTime(updatedAt)
	return n, nil
}
