package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/sentinel/sentinel/internal/coverage"
	"github.com/sentinel/sentinel/internal/findings"
	"github.com/sentinel/sentinel/internal/quality"
	"github.com/sentinel/sentinel/internal/risk"
	"github.com/sentinel/sentinel/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	switch cmd {
	case "scan":
		runScan()
	case "report":
		runReport()
	case "findings":
		runFindings()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, "Usage: sentinel <command> [flags]\n\nCommands:\n  scan      --db <path>  --repo <path>   analyse repo and write sentinel_* tables\n  report    --db <path>                  print summary report\n  findings  --db <path>  [--severity <critical|high|medium|low>]  list findings\n")
}

func getFlag(name string) string {
	for i, a := range os.Args {
		if a == "--"+name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func runScan() {
	dbPath := getFlag("db")
	repoPath := getFlag("repo")
	if dbPath == "" || repoPath == "" {
		fmt.Fprintln(os.Stderr, "scan requires --db and --repo")
		os.Exit(1)
	}

	db, err := store.Open(dbPath)
	mustOK(err, "open db")

	syms, err := db.FuncSymbols()
	mustOK(err, "load symbols")

	edges, err := db.CallEdges()
	mustOK(err, "load edges")

	blastMap, err := db.BlastTestMap()
	mustOK(err, "load blast_test_map")

	blastRows, err := db.BlastMetrics()
	mustOK(err, "load blast_metrics")

	implEdges, err := db.ImplementsEdges()
	mustOK(err, "load implements edges")

	riskIdx := risk.Build(blastRows)

	cov := coverage.Compute(syms, edges, implEdges, blastMap)

	qual, err := quality.Analyze(repoPath, syms)
	mustOK(err, "quality analysis")

	covRows := make([]store.CoverageRow, len(cov))
	for i, c := range cov {
		q := qual[c.SymbolID]
		score := qualityScore(c, q)
		covRows[i] = store.CoverageRow{
			SymbolID:      c.SymbolID,
			IsTested:      c.IsTested,
			DirectTests:   c.DirectTests,
			IndirectTests: c.IndirectTests,
			MinDepth:      c.MinDepth,
			HasErrorTest:  q.HasErrorTest,
			QualityScore:  score,
		}
	}

	mustOK(db.UpsertCoverage(covRows), "upsert coverage")

	findingRows := findings.Generate(syms, cov, qual, riskIdx)
	// Clear old findings first.
	for _, r := range findingRows {
		_ = r
	}
	mustOK(db.ReplaceFindings(findingRows), "replace findings")
	mustOK(db.SetMeta("last_scan_repo", repoPath), "set meta")

	fmt.Printf("scan complete: %d symbols, %d findings\n", len(syms), len(findingRows))
}

// qualityScore returns a 0..1 quality score for a symbol.
// 0 = completely untested; 1 = directly tested with error checks and assertions.
// Factors:
//   - direct test coverage (0..0.50): saturating ratio of direct_tests
//   - error check presence   (0..0.20): HasErrorTest bonus
//   - assertion presence     (0..0.15): !NoAssertions bonus
//   - indirect coverage      (0..0.15): indirect_tests when no direct tests
func qualityScore(c coverage.Result, q quality.SymbolQuality) float64 {
	if !c.IsTested {
		return 0
	}
	// Direct coverage: saturating (each additional test matters less).
	direct := float64(c.DirectTests) / float64(c.DirectTests+1) * 0.50
	// Error-handling test: adds meaningful coverage signal.
	var errCheck float64
	if q.HasErrorTest {
		errCheck = 0.20
	}
	// Assertion presence: tests without assertions are low-value.
	var assertion float64
	if !q.NoAssertions {
		assertion = 0.15
	}
	// Indirect coverage: transitively reachable from a test (weaker signal).
	indirect := float64(c.IndirectTests) / float64(c.IndirectTests+1) * 0.15

	score := direct + errCheck + assertion + indirect
	if score > 1.0 {
		score = 1.0
	}
	return score
}

func runReport() {
	dbPath := getFlag("db")
	if dbPath == "" {
		fmt.Fprintln(os.Stderr, "report requires --db")
		os.Exit(1)
	}
	db, err := store.Open(dbPath)
	mustOK(err, "open db")

	sql := db.SQL()

	var total, tested int
	sql.QueryRow(`SELECT COUNT(*), SUM(is_tested) FROM sentinel_coverage`).Scan(&total, &tested)

	pct := 0.0
	if total > 0 {
		pct = float64(tested) / float64(total) * 100
	}
	fmt.Printf("Function coverage: %d/%d (%.1f%%)\n\n", tested, total, pct)

	fmt.Println("Findings by severity:")
	rows, _ := sql.Query(`SELECT severity, COUNT(*) FROM sentinel_findings GROUP BY severity ORDER BY CASE severity WHEN 'critical' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 ELSE 4 END`)
	defer rows.Close()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for rows.Next() {
		var sev string
		var cnt int
		rows.Scan(&sev, &cnt)
		fmt.Fprintf(w, "  %-10s\t%d\n", sev, cnt)
	}
	w.Flush()

	fmt.Println("\nTop 10 untested by risk:")
	top, _ := sql.Query(`
		SELECT f.message, f.risk_score, f.blast_radius
		FROM sentinel_findings f
		WHERE f.kind='untested'
		ORDER BY f.risk_score DESC, f.blast_radius DESC
		LIMIT 10
	`)
	defer top.Close()
	w2 := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w2, "  %-60s\t%s\t%s\n", "Symbol", "Risk", "BlastRadius")
	for top.Next() {
		var msg string
		var rs float64
		var br int
		top.Scan(&msg, &rs, &br)
		fmt.Fprintf(w2, "  %-60s\t%.1f\t%d\n", msg, rs, br)
	}
	w2.Flush()
}

func runFindings() {
	dbPath := getFlag("db")
	sev := getFlag("severity")
	if dbPath == "" {
		fmt.Fprintln(os.Stderr, "findings requires --db")
		os.Exit(1)
	}
	db, err := store.Open(dbPath)
	mustOK(err, "open db")

	query := `SELECT kind, severity, risk_score, message, path, line FROM sentinel_findings`
	args := []interface{}{}
	if sev != "" {
		query += ` WHERE severity=?`
		args = append(args, sev)
	}
	query += ` ORDER BY CASE severity WHEN 'critical' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 ELSE 4 END, risk_score DESC`

	rows, err := db.SQL().Query(query, args...)
	mustOK(err, "query findings")
	defer rows.Close()

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "%-16s\t%-8s\t%-6s\t%s\n", "Kind", "Severity", "Risk", "Message")
	for rows.Next() {
		var kind, sev2, msg, path string
		var rs float64
		var line int
		rows.Scan(&kind, &sev2, &rs, &msg, &path, &line)
		fmt.Fprintf(w, "%-16s\t%-8s\t%-6.1f\t%s (%s:%d)\n", kind, sev2, rs, msg, path, line)
	}
	w.Flush()
}

func mustOK(err error, ctx string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error [%s]: %v\n", ctx, err)
		os.Exit(1)
	}
}
