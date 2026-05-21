package store

import (
	"database/sql"
	"fmt"
)

// CoverageRow holds data to upsert into sentinel_coverage.
type CoverageRow struct {
	SymbolID      int64
	IsTested      bool
	DirectTests   int
	IndirectTests int
	MinDepth      int
	HasErrorTest  bool
	QualityScore  float64
}

// UpsertCoverage writes coverage rows in a single transaction.
func (db *DB) UpsertCoverage(rows []CoverageRow) error {
	tx, err := db.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO sentinel_coverage
		    (symbol_id,is_tested,direct_tests,indirect_tests,min_depth,has_error_test,quality_score)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(symbol_id) DO UPDATE SET
		    is_tested=excluded.is_tested,
		    direct_tests=excluded.direct_tests,
		    indirect_tests=excluded.indirect_tests,
		    min_depth=excluded.min_depth,
		    has_error_test=excluded.has_error_test,
		    quality_score=excluded.quality_score
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range rows {
		if _, err := stmt.Exec(r.SymbolID, b2i(r.IsTested), r.DirectTests,
			r.IndirectTests, r.MinDepth, b2i(r.HasErrorTest), r.QualityScore); err != nil {
			return fmt.Errorf("upsert coverage %d: %w", r.SymbolID, err)
		}
	}
	return tx.Commit()
}

// FindingRow holds data to insert into sentinel_findings.
type FindingRow struct {
	SymbolID    int64
	Kind        string
	Severity    string
	RiskScore   float64
	BlastRadius int
	Message     string
	Path        string
	Line        int
}

// ReplaceFinding deletes existing findings for given symbol IDs and inserts fresh ones.
func (db *DB) ReplaceFindings(rows []FindingRow) error {
	tx, err := db.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Collect unique symbol IDs.
	seen := make(map[int64]bool)
	for _, r := range rows {
		seen[r.SymbolID] = true
	}

	delStmt, err := tx.Prepare(`DELETE FROM sentinel_findings WHERE symbol_id=?`)
	if err != nil {
		return err
	}
	defer delStmt.Close()
	for id := range seen {
		if _, err := delStmt.Exec(id); err != nil {
			return err
		}
	}

	insStmt, err := tx.Prepare(`
		INSERT INTO sentinel_findings (symbol_id,kind,severity,risk_score,blast_radius,message,path,line)
		VALUES (?,?,?,?,?,?,?,?)
	`)
	if err != nil {
		return err
	}
	defer insStmt.Close()
	for _, r := range rows {
		if _, err := insStmt.Exec(r.SymbolID, r.Kind, r.Severity, r.RiskScore,
			r.BlastRadius, r.Message, r.Path, r.Line); err != nil {
			return fmt.Errorf("insert finding %d: %w", r.SymbolID, err)
		}
	}
	return tx.Commit()
}

// ClearFindings drops all rows from sentinel_findings and sentinel_coverage.
func (db *DB) ClearFindings() error {
	_, err := db.sql.Exec(`DELETE FROM sentinel_findings; DELETE FROM sentinel_coverage;`)
	return err
}

// SetMeta writes a key/value pair into sentinel_meta.
func (db *DB) SetMeta(key, value string) error {
	_, err := db.sql.Exec(`INSERT INTO sentinel_meta(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// GetMeta reads a value from sentinel_meta; returns ("", sql.ErrNoRows) if absent.
func (db *DB) GetMeta(key string) (string, error) {
	var v string
	err := db.sql.QueryRow(`SELECT value FROM sentinel_meta WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", sql.ErrNoRows
	}
	return v, err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
