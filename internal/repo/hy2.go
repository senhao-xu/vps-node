package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var ErrHopConflict = errors.New("HY2 端口范围与本机节点冲突或没有可用的连续端口")

func setHopBackend(ctx context.Context, q execer, id int64, backend string) error {
	key := "hy2_backend." + strconv.FormatInt(id, 10)
	if backend == "" || backend == "auto" {
		_, err := q.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", key)
		return mapErr(err)
	}
	_, err := q.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, backend, nowUnix())
	return mapErr(err)
}

type HopRange struct {
	Start, End int
}

func ParseHopRange(raw string) (HopRange, bool) {
	lo, hi, ok := strings.Cut(raw, "-")
	start, err1 := strconv.Atoi(lo)
	end, err2 := strconv.Atoi(hi)
	if !ok || err1 != nil || err2 != nil || start < 1 || end > 65535 || start > end {
		return HopRange{}, false
	}
	return HopRange{start, end}, true
}

func (r HopRange) contains(port int) bool {
	return port >= r.Start && port <= r.End
}

type hopSettings struct {
	Mode     string `json:"hop_mode"`
	Interval string `json:"hop_interval"`
}

func (h hopSettings) managed() bool { return h.Mode == "auto" || h.Mode == "custom" }

// Reserve the range inside the node write transaction. Existing manual ranges
// may overlap one another, but a managed redirect must never take them over.
func prepareHopRange(ctx context.Context, q execer, serverID, nodeID int64, protocol string, port int, settings, status string) (string, error) {
	var candidate hopSettings
	if protocol == ProtocolHysteria2 {
		if err := json.Unmarshal([]byte(settings), &candidate); err != nil {
			return "", err
		}
	}
	if status == NodeStatusDisabled {
		return settings, nil
	}
	allocate := candidate.Mode == "auto" && candidate.Interval == ""
	rows, err := q.QueryContext(ctx, `SELECT port,protocol,protocol_settings FROM nodes
 WHERE server_id=? AND status='active' AND id<>?`, serverID, nodeID)
	if err != nil {
		return "", mapErr(err)
	}
	defer rows.Close()
	interval, hasRange := ParseHopRange(candidate.Interval)
	occupied := []HopRange{{port, port}}
	for rows.Next() {
		var p int
		var proto, raw string
		if err := rows.Scan(&p, &proto, &raw); err != nil {
			return "", err
		}
		occupied = append(occupied, HopRange{p, p})
		if candidate.managed() && interval.contains(p) {
			return "", ErrHopConflict
		}
		if proto != ProtocolHysteria2 {
			continue
		}
		var other hopSettings
		if err := json.Unmarshal([]byte(raw), &other); err != nil {
			return "", err
		}
		prev, ok := ParseHopRange(other.Interval)
		if !ok {
			continue
		}
		occupied = append(occupied, prev)
		if other.managed() && prev.contains(port) {
			return "", ErrHopConflict
		}
		if hasRange && (candidate.managed() || other.managed()) && interval.Start <= prev.End && prev.Start <= interval.End {
			return "", ErrHopConflict
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if allocate {
		// Prefer blocks below Linux's usual ephemeral range.
		for start := 30000; start >= 10000; start -= 1000 {
			block := HopRange{start, start + 999}
			free := true
			for _, used := range occupied {
				if block.Start <= used.End && used.Start <= block.End {
					free = false
					break
				}
			}
			if free {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal([]byte(settings), &fields); err != nil {
					return "", err
				}
				fields["hop_interval"] = json.RawMessage(fmt.Sprintf(`"%d-%d"`, block.Start, block.End))
				data, err := json.Marshal(fields)
				return string(data), err
			}
		}
		return "", ErrHopConflict
	}
	if candidate.managed() && (!hasRange || interval.contains(port)) {
		return "", ErrHopConflict
	}
	return settings, nil
}
