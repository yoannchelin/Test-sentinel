package store

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// DB wraps the shared archaeologist SQLite database and adds sentinel_* tables.
type DB struct {
	sql *sql.DB
}

// Open opens the shared DB at path and ensures sentinel_* tables exist.
func Open(path string) (*DB, error) {
	db, err := sql.Open("sqlite", path+"?_foreign_keys=on&_journal_mode=WAL")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	s := &DB{sql: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the underlying database.
func (db *DB) Close() error { return db.sql.Close() }

// SQL returns the raw sql.DB for use by sub-packages.
func (db *DB) SQL() *sql.DB { return db.sql }

const schema = `
CREATE TABLE IF NOT EXISTS sentinel_coverage (
    symbol_id      INTEGER PRIMARY KEY,
    is_tested      INTEGER NOT NULL DEFAULT 0,
    direct_tests   INTEGER NOT NULL DEFAULT 0,
    indirect_tests INTEGER NOT NULL DEFAULT 0,
    min_depth      INTEGER NOT NULL DEFAULT 0,
    has_error_test INTEGER NOT NULL DEFAULT 0,
    quality_score  REAL    NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS sentinel_findings (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    symbol_id    INTEGER NOT NULL,
    kind         TEXT    NOT NULL,
    severity     TEXT    NOT NULL,
    risk_score   REAL    NOT NULL DEFAULT 0,
    blast_radius INTEGER NOT NULL DEFAULT 0,
    message      TEXT    NOT NULL,
    path         TEXT    NOT NULL,
    line         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_sentinel_findings_sev  ON sentinel_findings(severity, risk_score DESC);
CREATE INDEX IF NOT EXISTS idx_sentinel_findings_kind ON sentinel_findings(kind);

CREATE TABLE IF NOT EXISTS sentinel_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
`

func (db *DB) migrate() error {
	_, err := db.sql.Exec(schema)
	return err
}
