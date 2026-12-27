package repo

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

type User struct {
	ID               int64
	UUID             string
	Username         string
	TokenHash        string
	Status           string
	TransferEnable   int64
	U                int64
	D                int64
	SpeedLimit       int64
	DeviceLimit      int64
	OnlineCount      int64
	LastOnlineAt     *time.Time
	StartedAt        *time.Time
	ExpiresAt        *time.Time
	TrafficResetMode string
	NextResetAt      *time.Time
	LastResetAt      *time.Time
	ResetCount       int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
	TrafficSource    string
}

func (u User) EffectiveStatus(now time.Time) string {
	if u.Status == UserStatusActive && u.ExpiresAt != nil && !u.ExpiresAt.After(now) {
		return UserStatusExpired
	}
	return u.Status
}

func (u User) UsedBytes() int64 {
	return u.U + u.D
}

type NewUser struct {
	UUID             string
	Username         string
	TokenHash        string
	Status           string
	TransferEnable   int64
	SpeedLimit       int64
	DeviceLimit      int64
	TrafficResetMode string
	StartedAt        *time.Time
	ExpiresAt        *time.Time
	TrafficSource    string
}

type UserFilter struct {
	Query        string
	TokenHash    string
	Status       string
	Expiry       string
	GroupID      int64
	Online       *bool
	ExpiringDays int
	NearQuota    bool
	SortBy       string
	SortDir      string
	Page         int
	PageSize     int
}

const (
	UserStatusActive   = "active"
	UserStatusDisabled = "disabled"
	UserStatusExpired  = "expired"
)

const (
	TrafficResetNone               = "none"
	TrafficResetMonthlyCalendar    = "monthly_calendar"
	TrafficResetMonthlyAnniversary = "monthly_anniversary"
	TrafficResetYearly             = "yearly"
)

func ValidTrafficResetMode(mode string) bool {
	switch mode {
	case TrafficResetNone, TrafficResetMonthlyCalendar, TrafficResetMonthlyAnniversary, TrafficResetYearly:
		return true
	}
	return false
}

const (
	TrafficSourceCustom = "custom"
	TrafficSourceGroup  = "group"
)

func ValidTrafficSource(source string) bool {
	switch source {
	case TrafficSourceCustom, TrafficSourceGroup:
		return true
	}
	return false
}

const userSelect = `SELECT id, uuid, username, token_hash, status, transfer_enable, u, d, speed_limit, device_limit, online_count, last_online_at, started_at, expires_at, traffic_reset_mode, next_reset_at, last_reset_at, reset_count, created_at, updated_at, traffic_source FROM users`

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func insertUserExec(ctx context.Context, q execer, n NewUser) (int64, error) {
	if n.Status == "" {
		n.Status = UserStatusActive
	}
	mode := n.TrafficResetMode
	if mode == "" {
		mode = TrafficResetNone
	}
	source := n.TrafficSource
	if source == "" {
		source = TrafficSourceCustom
	}
	now := nowUnix()
	nextReset := ComputeNextTrafficReset(mode, n.StartedAt, time.Unix(now, 0))
	res, err := q.ExecContext(ctx,
		`INSERT INTO users (uuid, username, token_hash, status, transfer_enable, u, d, speed_limit, device_limit, traffic_reset_mode, next_reset_at, started_at, expires_at, created_at, updated_at, traffic_source)
		 VALUES (?, ?, ?, ?, ?, 0, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.UUID, n.Username, n.TokenHash, n.Status, n.TransferEnable, n.SpeedLimit, n.DeviceLimit,
		mode, timeArg(nextReset), timeArg(n.StartedAt), timeArg(n.ExpiresAt), now, now, source)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

func getUserExec(ctx context.Context, q execer, id int64) (User, error) {
	row := q.QueryRowContext(ctx, userSelect+` WHERE id = ?`, id)
	return scanUser(row.Scan)
}

func (r *Repo) CreateUser(ctx context.Context, n NewUser) (int64, error) {
	return insertUserExec(ctx, r.DB, n)
}

func (r *Repo) GetUser(ctx context.Context, id int64) (User, error) {
	return getUserExec(ctx, r.DB, id)
}

func (r *Repo) GetUserByUUID(ctx context.Context, uuid string) (User, error) {
	row := r.DB.QueryRowContext(ctx, userSelect+` WHERE uuid = ?`, uuid)
	return scanUser(row.Scan)
}

func (r *Repo) GetUserByTokenHash(ctx context.Context, tokenHash string) (User, error) {
	row := r.DB.QueryRowContext(ctx, userSelect+` WHERE token_hash = ?`, tokenHash)
	return scanUser(row.Scan)
}

func userOrderBy(sortBy, sortDir string) string {
	dir := "DESC"
	if sortDir == "asc" {
		dir = "ASC"
	}
	switch sortBy {
	case "username":
		return "LOWER(username) " + dir + ", id DESC"
	case "traffic":
		return "(u + d) " + dir + ", id DESC"
	case "expires_at":
		return "CASE WHEN expires_at IS NULL THEN 1 ELSE 0 END ASC, expires_at " + dir + ", id DESC"
	case "online_count":
		return "online_count " + dir + ", id DESC"
	case "created_at":
		return "created_at " + dir + ", id DESC"
	default:
		if sortBy == "id" && sortDir == "asc" {
			return "id ASC"
		}
		return "id DESC"
	}
}

func (r *Repo) ListUsers(ctx context.Context, f UserFilter) ([]User, int64, error) {
	where := []string{"1 = 1"}
	args := []any{}
	now := r.CurrentTime()
	if f.Query != "" {
		tokenHash := f.TokenHash
		if tokenHash == "" {
			tokenHash = f.Query
		}
		where = append(where, `(uuid = ? OR token_hash = ? OR EXISTS (SELECT 1 FROM user_subscriptions us WHERE us.user_id = users.id AND us.token_hash = ?) OR LOWER(username) LIKE ? ESCAPE '\')`)
		args = append(args, f.Query, tokenHash, tokenHash, "%"+strings.ToLower(escapeLike(f.Query))+"%")
	}
	if f.Status == UserStatusExpired {
		where = append(where, "(status = 'expired' OR (status = 'active' AND expires_at <= ?))")
		args = append(args, now.Unix())
	} else if f.Status != "" {
		if f.Status == UserStatusActive {
			where = append(where, "(expires_at IS NULL OR expires_at > ?)")
			args = append(args, now.Unix())
		}
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	switch f.Expiry {
	case "valid":
		where = append(where, "(expires_at IS NULL OR expires_at > ?)")
		args = append(args, now.Unix())
	case "expired":
		where = append(where, "expires_at IS NOT NULL AND expires_at <= ?")
		args = append(args, now.Unix())
	}
	if f.GroupID > 0 {
		where = append(where, `EXISTS (SELECT 1 FROM user_groups ug WHERE ug.user_id = users.id AND ug.group_id = ?)`)
		args = append(args, f.GroupID)
	}
	if f.Online != nil {
		if *f.Online {
			where = append(where, "online_count > 0")
		} else {
			where = append(where, "online_count = 0")
		}
	}
	if f.ExpiringDays > 0 {
		cutoff := now.Add(time.Duration(f.ExpiringDays) * 24 * time.Hour)
		where = append(where, "(status = 'active' AND expires_at IS NOT NULL AND expires_at > ? AND expires_at <= ?)")
		args = append(args, now.Unix(), cutoff.Unix())
	}
	if f.NearQuota {
		where = append(where, "(transfer_enable > 0 AND CAST(u + d AS REAL) >= CAST(transfer_enable AS REAL) * 0.9)")
	}
	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, mapErr(err)
	}

	page, size := normalizePage(f.Page, f.PageSize)
	orderBy := userOrderBy(f.SortBy, f.SortDir)
	rows, err := r.DB.QueryContext(ctx,
		userSelect+` WHERE `+whereSQL+` ORDER BY `+orderBy+` LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			return nil, 0, mapErr(err)
		}
		users = append(users, u)
	}
	return users, total, rows.Err()
}

func (r *Repo) ListUsersAll(ctx context.Context) ([]User, error) {
	rows, err := r.DB.QueryContext(ctx, userSelect+` ORDER BY id ASC`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r *Repo) CountUsers(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, mapErr(err)
}

func (r *Repo) ListEligibleUsersByServer(ctx context.Context, serverID int64, now time.Time) ([]User, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT u.id, u.uuid, u.username, u.token_hash, u.status, u.transfer_enable, u.u, u.d, u.speed_limit, u.device_limit, u.online_count, u.last_online_at, u.started_at, u.expires_at, u.traffic_reset_mode, u.next_reset_at, u.last_reset_at, u.reset_count, u.created_at, u.updated_at, u.traffic_source
		 FROM users u
		 JOIN `+effectiveUserNodesByServerSQL()+` un ON un.user_id = u.id
		 WHERE u.status = 'active'
		   AND (u.started_at IS NULL OR u.started_at <= ?)
		   AND (u.expires_at IS NULL OR u.expires_at > ?)
		   AND (u.transfer_enable = 0 OR (u.u + u.d) < u.transfer_enable)
		 GROUP BY u.id ORDER BY u.id`, serverID, serverID, now.Unix(), now.Unix())
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			return nil, mapErr(err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (r *Repo) SetUserStatus(ctx context.Context, id int64, status string) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE users SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) SetUserTransferEnable(ctx context.Context, id int64, transferEnable int64) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE users SET transfer_enable = ?, updated_at = ? WHERE id = ?`, transferEnable, nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) SetUserExpiry(ctx context.Context, id int64, startedAt, expiresAt *time.Time) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE users SET started_at = ?, expires_at = ?, updated_at = ? WHERE id = ?`,
		timeArg(startedAt), timeArg(expiresAt), nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) ResetUserTokenHash(ctx context.Context, id int64, tokenHash string) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE users SET token_hash = ?, updated_at = ? WHERE id = ?`, tokenHash, nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) ResetUserTraffic(ctx context.Context, id int64) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE users SET u = 0, d = 0, updated_at = ? WHERE id = ?`, nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) AddUserUsedBytes(ctx context.Context, id int64, uploadBytes, downloadBytes int64) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE users SET u = u + ?, d = d + ?, updated_at = ? WHERE id = ?`,
		uploadBytes, downloadBytes, nowUnix(), id)
	return mapErr(err)
}

func (r *Repo) DeleteUser(ctx context.Context, id int64) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	return mapErr(err)
}

func scanUser(scan func(dest ...any) error) (User, error) {
	var u User
	var lastOnlineAt, startedAt, expiresAt, nextResetAt, lastResetAt sql.NullInt64
	var createdAt, updatedAt int64
	err := scan(&u.ID, &u.UUID, &u.Username, &u.TokenHash, &u.Status, &u.TransferEnable, &u.U, &u.D,
		&u.SpeedLimit, &u.DeviceLimit, &u.OnlineCount, &lastOnlineAt,
		&startedAt, &expiresAt, &u.TrafficResetMode, &nextResetAt, &lastResetAt, &u.ResetCount,
		&createdAt, &updatedAt, &u.TrafficSource)
	if err != nil {
		return User{}, mapErr(err)
	}
	u.LastOnlineAt = toTimePtr(lastOnlineAt)
	u.StartedAt = toTimePtr(startedAt)
	u.ExpiresAt = toTimePtr(expiresAt)
	u.NextResetAt = toTimePtr(nextResetAt)
	u.LastResetAt = toTimePtr(lastResetAt)
	u.CreatedAt = toTime(createdAt)
	u.UpdatedAt = toTime(updatedAt)
	return u, nil
}
