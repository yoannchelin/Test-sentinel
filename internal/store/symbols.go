package store

// Symbol is a row from the archaeologist `symbols` table.
type Symbol struct {
	ID       int64
	Name     string
	Kind     string // 'func', 'method', 'type', ...
	Path     string // source file path
	Line     int
	IsTest   bool   // file is a test file (_test.go / *.test.ts / *.spec.ts)
	Package  string
	Language string // 'go', 'typescript', 'javascript', ...
}

// Edge is a row from the archaeologist `edges` table.
type Edge struct {
	FromID   int64
	ToID     int64
	Relation string // 'calls', 'implements', ...
}

// BlastMetric is a row from blast_metrics (may be absent).
type BlastMetric struct {
	SymbolID      int64
	RiskScore     float64
	TransitiveIn  int
}

// FuncSymbols returns all func/method symbols from the archaeologist DB.
func (db *DB) FuncSymbols() ([]Symbol, error) {
	rows, err := db.sql.Query(`
		SELECT s.id, s.name, s.kind, f.path, COALESCE(s.line_start,0),
		       COALESCE(f.is_test,0), COALESCE(f.package,''), COALESCE(f.language,'go')
		FROM symbols s
		JOIN files f ON f.id = s.file_id
		WHERE s.kind IN ('func','method')
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var sym Symbol
		var isTest int
		if err := rows.Scan(&sym.ID, &sym.Name, &sym.Kind, &sym.Path,
			&sym.Line, &isTest, &sym.Package, &sym.Language); err != nil {
			return nil, err
		}
		sym.IsTest = isTest == 1
		out = append(out, sym)
	}
	return out, rows.Err()
}

// ImplementsEdges returns all 'implements' edges (src=concrete, dst=interface method).
// Used to infer coverage of interface methods from their concrete implementations.
func (db *DB) ImplementsEdges() ([]Edge, error) {
	rows, err := db.sql.Query(`SELECT src, dst FROM edges WHERE relation='implements'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.FromID, &e.ToID); err != nil {
			return nil, err
		}
		e.Relation = "implements"
		out = append(out, e)
	}
	return out, rows.Err()
}

// CallEdges returns all 'calls' edges.
func (db *DB) CallEdges() ([]Edge, error) {
	rows, err := db.sql.Query(`SELECT src, dst FROM edges WHERE relation='calls'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.FromID, &e.ToID); err != nil {
			return nil, err
		}
		e.Relation = "calls"
		out = append(out, e)
	}
	return out, rows.Err()
}

// BlastMetrics returns blast_metrics rows if the table exists; empty slice otherwise.
func (db *DB) BlastMetrics() ([]BlastMetric, error) {
	// Gracefully degrade if blast_metrics doesn't exist.
	var exists int
	db.sql.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='blast_metrics'`).Scan(&exists)
	if exists == 0 {
		return nil, nil
	}
	rows, err := db.sql.Query(`SELECT symbol_id, COALESCE(risk_score,0), COALESCE(transitive_in,0) FROM blast_metrics`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlastMetric
	for rows.Next() {
		var m BlastMetric
		if err := rows.Scan(&m.SymbolID, &m.RiskScore, &m.TransitiveIn); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// BlastTestMap returns symbol IDs already mapped by blast_test_map if available.
// Returns nil map if the table is absent (caller must do its own BFS).
// blast_test_map schema: (test_symbol, prod_symbol, depth)
func (db *DB) BlastTestMap() (map[int64]bool, error) {
	var exists int
	db.sql.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='blast_test_map'`).Scan(&exists)
	if exists == 0 {
		return nil, nil
	}
	rows, err := db.sql.Query(`SELECT prod_symbol FROM blast_test_map`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		m[id] = true
	}
	return m, rows.Err()
}
