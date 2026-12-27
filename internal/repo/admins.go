package repo

import (
	"context"
	"database/sql"
	"time"
)

type Admin struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const SetupCompletedKey = "setup_completed"

type SetupState struct {
	HasAdmin  bool
	Completed bool
}

func (state SetupState) Required() bool {
	return !state.HasAdmin && !state.Completed
}

func (store *Repo) SetupState(ctx context.Context) (SetupState, error) {
	return readSetupState(ctx, store.DB)
}

func readSetupState(ctx context.Context, database execer) (SetupState, error) {
	var state SetupState
	err := database.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM admins), EXISTS(SELECT 1 FROM settings WHERE key = ?)`, SetupCompletedKey).
		Scan(&state.HasAdmin, &state.Completed)
	return state, err
}

func (store *Repo) CreateInitialAdmin(ctx context.Context, username, passwordHash string, startSession func(*sql.Tx, int64) error) (int64, error) {
	var adminID int64
	err := Tx(ctx, store.DB, func(tx *sql.Tx) error {
		state, err := readSetupState(ctx, tx)
		if err != nil {
			return err
		}
		if !state.Required() {
			return ErrConflict
		}
		adminID, err = insertAdmin(ctx, tx, username, passwordHash)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, 'true', ?)`, SetupCompletedKey, nowUnix()); err != nil {
			return mapErr(err)
		}
		if startSession != nil {
			return startSession(tx, adminID)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return adminID, nil
}

func (r *Repo) CreateAdmin(ctx context.Context, username, passwordHash string) (int64, error) {
	return insertAdmin(ctx, r.DB, username, passwordHash)
}

func insertAdmin(ctx context.Context, database execer, username, passwordHash string) (int64, error) {
	now := nowUnix()
	res, err := database.ExecContext(ctx,
		`INSERT INTO admins (username, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		username, passwordHash, now, now)
	if err != nil {
		return 0, mapErr(err)
	}
	return res.LastInsertId()
}

func (r *Repo) GetAdmin(ctx context.Context, id int64) (Admin, error) {
	var a Admin
	var createdAt, updatedAt int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT id, username, password_hash, created_at, updated_at FROM admins WHERE id = ?`, id).
		Scan(&a.ID, &a.Username, &a.PasswordHash, &createdAt, &updatedAt)
	if err != nil {
		return Admin{}, mapErr(err)
	}
	a.CreatedAt = toTime(createdAt)
	a.UpdatedAt = toTime(updatedAt)
	return a, nil
}

func (r *Repo) GetAdminByUsername(ctx context.Context, username string) (Admin, error) {
	var a Admin
	var createdAt, updatedAt int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT id, username, password_hash, created_at, updated_at FROM admins WHERE username = ?`, username).
		Scan(&a.ID, &a.Username, &a.PasswordHash, &createdAt, &updatedAt)
	if err != nil {
		return Admin{}, mapErr(err)
	}
	a.CreatedAt = toTime(createdAt)
	a.UpdatedAt = toTime(updatedAt)
	return a, nil
}

func (r *Repo) CountAdmins(ctx context.Context) (int64, error) {
	var n int64
	err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins`).Scan(&n)
	return n, mapErr(err)
}

func (r *Repo) UpdateAdminPassword(ctx context.Context, id int64, passwordHash string) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE admins SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash, nowUnix(), id)
	return mapErr(err)
}

// UpdateAdminPasswordAndRotateSessions updates the admin's password hash,
// removes all existing sessions for that admin, and creates a replacement
// session inside one transaction. It returns the token hashes of every
// invalidated session so callers can disconnect active streams immediately.
func (r *Repo) UpdateAdminPasswordAndRotateSessions(ctx context.Context, id int64, passwordHash string, startSession func(*sql.Tx) error) ([]string, error) {
	var revoked []string
	err := Tx(ctx, r.DB, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT token_hash FROM admin_sessions WHERE admin_id = ?`, id)
		if err != nil {
			return mapErr(err)
		}
		for rows.Next() {
			var hash string
			if err := rows.Scan(&hash); err != nil {
				rows.Close()
				return mapErr(err)
			}
			revoked = append(revoked, hash)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return mapErr(err)
		}
		rows.Close()

		res, err := tx.ExecContext(ctx,
			`UPDATE admins SET password_hash = ?, updated_at = ? WHERE id = ?`,
			passwordHash, nowUnix(), id)
		if err != nil {
			return mapErr(err)
		}
		if rowsAffected(res) == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE admin_id = ?`, id); err != nil {
			return mapErr(err)
		}
		if startSession != nil {
			return startSession(tx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}
