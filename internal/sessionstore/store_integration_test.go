package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/clysnelzum/workey/internal/pool"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func integrationStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("WORKEY_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("WORKEY_TEST_POSTGRES_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid WORKEY_TEST_POSTGRES_DSN")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal("open test database")
	}
	schema := fmt.Sprintf("sessionstore_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		admin.Close()
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		_ = admin.Close()
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := Open("pgx", u.String())
	if err != nil {
		t.Fatal("open session store")
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return s, ctx
}

func fixture(id, secret string) pool.Session {
	return pool.Session{ID: id, LiAt: secret, JSESSIONID: "js-" + secret}
}

func TestPostgresVersioningAndValidity(t *testing.T) {
	s, ctx := integrationStore(t)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("idempotent migration: %v", err)
	}
	first := fixture("alpha", "secret-one")
	if err := s.Import(ctx, []pool.Session{first}); err != nil {
		t.Fatalf("initial import: %v", err)
	}
	before, err := s.List(ctx, true)
	if err != nil || len(before) != 1 {
		t.Fatalf("initial active listing: %#v, %v", before, err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := s.Import(ctx, []pool.Session{first}); err != nil {
		t.Fatalf("identical import: %v", err)
	}
	after, _ := s.List(ctx, true)
	if len(after) != 1 || after[0].VersionID != before[0].VersionID || !after[0].LastSeenAt.After(before[0].LastSeenAt) {
		t.Fatalf("identical payload should update last_seen only: before=%#v after=%#v", before, after)
	}

	other := fixture("unchanged", "secret-other")
	if err := s.Import(ctx, []pool.Session{other}); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, []pool.Session{fixture("alpha", "secret-two")}); err != nil {
		t.Fatalf("rotating import: %v", err)
	}
	active, _ := s.List(ctx, true)
	history, _ := s.List(ctx, false)
	if len(active) != 2 || len(history) != 1 {
		t.Fatalf("expected two active and one invalidated version, active=%#v history=%#v", active, history)
	}
	var oldID int64
	for _, v := range history {
		oldID = v.VersionID
		if v.SessionID != "alpha" || v.InvalidatedAt == nil {
			t.Fatalf("bad invalidated metadata: %#v", v)
		}
	}
	// Listing metadata must never include credential fields.
	for _, v := range append(active, history...) {
		if v.VersionID == oldID && v.SessionID != "alpha" {
			t.Fatalf("unexpected metadata: %#v", v)
		}
	}
	loaded, err := s.Active(ctx)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("active source returned %#v, %v", loaded, err)
	}
	for _, sess := range loaded {
		if sess.ID == "alpha" && sess.LiAt != "secret-two" {
			t.Fatalf("active source did not return latest payload: %#v", sess)
		}
	}

	if err := s.SetValid(ctx, "alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetValid(ctx, "alpha", true); err != nil {
		t.Fatal(err)
	}
	active, _ = s.List(ctx, true)
	if len(active) != 2 {
		t.Fatalf("activation should restore latest version: %#v", active)
	}
	if err := s.SetValid(ctx, "alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, []pool.Session{fixture("alpha", "secret-three")}); err != nil {
		t.Fatal(err)
	}
	active, _ = s.List(ctx, true)
	for _, v := range active {
		if v.SessionID == "alpha" {
			t.Fatal("import reactivated a manually disabled session")
		}
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE session_versions SET payload=NULL WHERE session_id='alpha' AND valid=false AND version_id=(SELECT max(version_id) FROM session_versions WHERE session_id='alpha')`); err != nil {
		t.Fatalf("purge disabled payload: %v", err)
	}
	if err := s.Import(ctx, []pool.Session{fixture("alpha", "secret-four")}); err != nil {
		t.Fatalf("import after payload purge: %v", err)
	}
	active, _ = s.List(ctx, true)
	for _, v := range active {
		if v.SessionID == "alpha" {
			t.Fatal("import after payload purge reactivated a disabled session")
		}
	}
	if err := s.SetValid(ctx, "alpha", true); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresImportRollbackAndConcurrency(t *testing.T) {
	s, ctx := integrationStore(t)
	if err := s.Import(ctx, []pool.Session{fixture("rollback", "old")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE session_versions ADD CONSTRAINT reject_boom CHECK (session_id <> 'boom')`); err != nil {
		t.Fatal(err)
	}
	err := s.Import(ctx, []pool.Session{fixture("rollback", "new"), fixture("boom", "blocked")})
	if err == nil {
		t.Fatal("expected database constraint failure")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM session_versions WHERE session_id='rollback'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("earlier rotation was not rolled back: count=%d err=%v", count, err)
	}
	var valid bool
	if err := s.db.QueryRowContext(ctx, `SELECT valid FROM session_versions WHERE session_id='rollback'`).Scan(&valid); err != nil || !valid {
		t.Fatalf("old row should remain active after rollback: valid=%v err=%v", valid, err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO session_versions(session_id,payload,valid) VALUES('invalid-null',NULL,true)`); err == nil {
		t.Fatal("database accepted a valid version with no payload")
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.Import(ctx, []pool.Session{fixture("concurrent", "same")})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent import: %v", err)
		}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM session_versions WHERE session_id='concurrent'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("concurrent idempotent imports made %d versions: %v", count, err)
	}
}
