// Package store persists everything in a single SQLite database.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS domains (
	id               INTEGER PRIMARY KEY,
	name             TEXT    NOT NULL UNIQUE,
	dkim_selector    TEXT    NOT NULL,
	dkim_private_key TEXT    NOT NULL,
	active           INTEGER NOT NULL DEFAULT 1,
	created_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS api_keys (
	id              INTEGER PRIMARY KEY,
	name            TEXT    NOT NULL,
	prefix          TEXT    NOT NULL,
	key_hash        TEXT    NOT NULL UNIQUE,
	domains         TEXT    NOT NULL DEFAULT '',
	recipients      TEXT    NOT NULL DEFAULT '',
	origins         TEXT    NOT NULL DEFAULT '',
	ips             TEXT    NOT NULL DEFAULT '',
	rate_per_minute INTEGER NOT NULL DEFAULT 0,
	rate_per_hour   INTEGER NOT NULL DEFAULT 0,
	allow_smtp      INTEGER NOT NULL DEFAULT 1,
	allow_api       INTEGER NOT NULL DEFAULT 1,
	active          INTEGER NOT NULL DEFAULT 1,
	created_at      INTEGER NOT NULL,
	last_used_at    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS messages (
	id           INTEGER PRIMARY KEY,
	message_id   TEXT    NOT NULL,
	api_key_id   INTEGER NOT NULL DEFAULT 0,
	api_key_name TEXT    NOT NULL DEFAULT '',
	source       TEXT    NOT NULL,
	client_ip    TEXT    NOT NULL DEFAULT '',
	mail_from    TEXT    NOT NULL,
	subject      TEXT    NOT NULL DEFAULT '',
	size         INTEGER NOT NULL,
	raw          BLOB,
	created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_created ON messages(created_at);

CREATE TABLE IF NOT EXISTS deliveries (
	id              INTEGER PRIMARY KEY,
	message_id      INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	rcpt            TEXT    NOT NULL,
	status          TEXT    NOT NULL,
	attempts        INTEGER NOT NULL DEFAULT 0,
	next_attempt_at INTEGER NOT NULL,
	last_code       INTEGER NOT NULL DEFAULT 0,
	last_error      TEXT    NOT NULL DEFAULT '',
	via             TEXT    NOT NULL DEFAULT '',
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS deliveries_due ON deliveries(status, next_attempt_at);
CREATE INDEX IF NOT EXISTS deliveries_message ON deliveries(message_id);
CREATE INDEX IF NOT EXISTS deliveries_created ON deliveries(created_at);

CREATE TABLE IF NOT EXISTS events (
	id          INTEGER PRIMARY KEY,
	ts          INTEGER NOT NULL,
	level       TEXT    NOT NULL,
	kind        TEXT    NOT NULL,
	message_id  INTEGER NOT NULL DEFAULT 0,
	delivery_id INTEGER NOT NULL DEFAULT 0,
	ip          TEXT    NOT NULL DEFAULT '',
	text        TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS events_ts ON events(ts);
CREATE INDEX IF NOT EXISTS events_message ON events(message_id);

CREATE TABLE IF NOT EXISTS ip_blocks (
	id         INTEGER PRIMARY KEY,
	cidr       TEXT    NOT NULL UNIQUE,
	note       TEXT    NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS suppressions (
	email      TEXT    PRIMARY KEY,
	reason     TEXT    NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
`

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	path := filepath.ToSlash(filepath.Join(dataDir, "mailer.db"))
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A single connection serialises all access, which avoids SQLITE_BUSY
	// entirely and is plenty for transactional volumes.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// Additive migrations for databases created by older versions.
	for _, m := range []string{
		`ALTER TABLE api_keys ADD COLUMN kind TEXT NOT NULL DEFAULT 'server'`,
		`CREATE INDEX IF NOT EXISTS messages_key ON messages(api_key_id, created_at)`,
		// Keys created before key types existed: ones with allowed websites are browser keys.
		`UPDATE api_keys SET kind = 'browser' WHERE kind = 'server' AND origins != ''`,
	} {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() int64 { return time.Now().Unix() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Purge removes messages older than the retention period, expired IP bans
// and old events.
func (s *Store) Purge(ctx context.Context, retentionDays int) (int64, error) {
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	res, err := s.db.ExecContext(ctx, `DELETE FROM messages WHERE created_at < ? AND id NOT IN
		(SELECT message_id FROM deliveries WHERE status IN ('queued','deferred','sending'))`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE ts < ?`, cutoff); err != nil {
		return n, err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM ip_blocks WHERE expires_at > 0 AND expires_at < ?`, now())
	return n, err
}
