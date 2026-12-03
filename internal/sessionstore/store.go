// Package sessionstore persists versioned pool sessions in PostgreSQL.
package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/clysnelzum/workey/internal/pool"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type Source interface {
	Active(ctx context.Context) ([]pool.Session, error)
}

// Version contains only non-secret session version metadata.
type Version struct {
	VersionID     int64      `json:"version_id"`
	SessionID     string     `json:"session_id"`
	Valid         bool       `json:"valid"`
	ImportedAt    time.Time  `json:"imported_at"`
	LastSeenAt    time.Time  `json:"last_seen_at"`
	InvalidatedAt *time.Time `json:"invalidated_at,omitempty"`
}

type Store struct{ db *sql.DB }

func Open(driver, dsn string) (*Store, error) {
	if driver == "postgres" {
		driver = "pgx"
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, errors.New("open session store: database configuration invalid")
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Active returns the credentials belonging to currently valid versions.
func (s *Store) Active(ctx context.Context) ([]pool.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM session_versions WHERE valid ORDER BY version_id`)
	if err != nil {
		return nil, safe("read active sessions", err)
	}
	defer rows.Close()
	var sessions []pool.Session
	for rows.Next() {
		var payload []byte
		var sess pool.Session
		if err := rows.Scan(&payload); err != nil {
			return nil, safe("read active session", err)
		}
		if err := json.Unmarshal(payload, &sess); err != nil {
			return nil, errors.New("read active session: stored payload is invalid")
		}
		sessions = append(sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, safe("read active sessions", err)
	}
	return sessions, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return safe("begin migration", err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(724193850)`); err != nil {
		return safe("lock migration", err)
	}
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS session_versions (
 version_id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 session_id TEXT NOT NULL,
 payload JSONB,
 valid BOOLEAN NOT NULL DEFAULT TRUE,
 imported_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
 last_seen_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
 invalidated_at TIMESTAMPTZ,
 CONSTRAINT session_versions_valid_payload CHECK (NOT valid OR payload IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS session_versions_one_valid
 ON session_versions(session_id) WHERE valid;
CREATE INDEX IF NOT EXISTS session_versions_order
 ON session_versions(session_id, version_id DESC);
CREATE INDEX IF NOT EXISTS session_versions_list_order
 ON session_versions(valid, imported_at DESC, version_id DESC);`)
	if err != nil {
		return safe("create session schema", err)
	}
	if err = tx.Commit(); err != nil {
		return safe("commit migration", err)
	}
	return nil
}

func (s *Store) Import(ctx context.Context, sessions []pool.Session) error {
	if len(sessions) == 0 {
		return errors.New("import sessions: empty input")
	}
	if err := pool.ValidateSessions(sessions); err != nil {
		return errors.New("import sessions: validation failed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return safe("begin import", err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `LOCK TABLE session_versions IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return safe("serialize import", err)
	}
	for _, sess := range sessions {
		payload, _ := json.Marshal(sess)
		var id int64
		var valid bool
		var same bool
		err = tx.QueryRowContext(ctx, `SELECT version_id,valid,COALESCE(payload=$2::jsonb,false) FROM session_versions WHERE session_id=$1 ORDER BY version_id DESC LIMIT 1 FOR UPDATE`, sess.ID, payload).Scan(&id, &valid, &same)
		if err == nil && same {
			if _, err = tx.ExecContext(ctx, `UPDATE session_versions SET last_seen_at=clock_timestamp() WHERE version_id=$1`, id); err != nil {
				return safe("update last-seen time", err)
			}
			continue
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return safe("read session version", err)
		}
		if err == nil && valid {
			if _, err = tx.ExecContext(ctx, `UPDATE session_versions SET valid=false,invalidated_at=clock_timestamp() WHERE version_id=$1`, id); err != nil {
				return safe("rotate session version", err)
			}
		}
		newValid := true
		if err == nil {
			// A deliberate disable is attached to the latest version, not its
			// credentials. Carry it forward when those credentials rotate.
			newValid = valid
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO session_versions(session_id,payload,valid,invalidated_at,imported_at,last_seen_at) VALUES($1,$2,$3,CASE WHEN $3 THEN NULL ELSE clock_timestamp() END,clock_timestamp(),clock_timestamp())`, sess.ID, payload, newValid)
		if err != nil {
			return safe("insert session version", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return safe("commit import", err)
	}
	return nil
}

func (s *Store) List(ctx context.Context, valid bool) ([]Version, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT version_id,session_id,valid,imported_at,last_seen_at,invalidated_at FROM session_versions WHERE valid=$1 ORDER BY imported_at DESC,version_id DESC`, valid)
	if err != nil {
		return nil, safe("list session versions", err)
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.VersionID, &v.SessionID, &v.Valid, &v.ImportedAt, &v.LastSeenAt, &v.InvalidatedAt); err != nil {
			return nil, safe("read session versions", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, safe("read session versions", err)
	}
	return out, nil
}

func (s *Store) SetValid(ctx context.Context, sessionID string, valid bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return safe("begin validity update", err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `LOCK TABLE session_versions IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return safe("serialize validity update", err)
	}
	var id int64
	var payload []byte
	err = tx.QueryRowContext(ctx, `SELECT version_id,payload FROM session_versions WHERE session_id=$1 ORDER BY version_id DESC LIMIT 1 FOR UPDATE`, sessionID).Scan(&id, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("set session validity: session not found")
	}
	if err != nil {
		return safe("read latest session version", err)
	}
	if valid && payload == nil {
		return errors.New("set session validity: latest version has no payload")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE session_versions SET valid=false,invalidated_at=CASE WHEN valid THEN clock_timestamp() ELSE invalidated_at END WHERE session_id=$1 AND valid`, sessionID); err != nil {
		return safe("disable session versions", err)
	}
	if valid {
		if _, err = tx.ExecContext(ctx, `UPDATE session_versions SET valid=true,invalidated_at=NULL WHERE version_id=$1`, id); err != nil {
			return safe("activate session version", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return safe("commit validity update", err)
	}
	return nil
}

func safe(op string, err error) error {
	_ = err
	return fmt.Errorf("%s: database operation failed", op)
}
