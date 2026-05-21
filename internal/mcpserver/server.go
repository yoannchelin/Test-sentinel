package mcpserver

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/sentinel/sentinel/internal/store"
)

// New creates and configures the MCP server with all 4 tools.
func New(db *store.DB) *server.MCPServer {
	s := server.NewMCPServer("sentinel", "0.1.0",
		server.WithToolCapabilities(true),
	)

	s.AddTool(coverageReportTool(db))
    s.AddTool(untestedSymbolsTool(db))
    s.AddTool(shallowTestsTool(db))
    s.AddTool(generateTestPlanTool(db))

	return s
}

// ---------- coverage_report ----------

func coverageReportTool(db *store.DB) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("coverage_report",
		mcp.WithDescription("Global test coverage report: % functions tested, distribution by severity, top 10 untested by risk score."),
		mcp.WithString("path", mcp.Description("Optional file/package path filter (substring match)")),
	)
	return t, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		pathFilter := req.GetString("path", "")
		return coverageReport(db.SQL(), pathFilter)
	}
}

func coverageReport(sql *sql.DB, pathFilter string) (*mcp.CallToolResult, error) {
	whereClause := ""
	args := []interface{}{}
	if pathFilter != "" {
		whereClause = "WHERE f.path LIKE ?"
		args = append(args, "%"+pathFilter+"%")
	}

	var total, tested int
	sql.QueryRow(fmt.Sprintf(`
		SELECT COUNT(*), COALESCE(SUM(sc.is_tested),0)
		FROM sentinel_coverage sc
		JOIN symbols s ON s.id=sc.symbol_id
		JOIN files f ON f.id=s.file_id
		%s`, whereClause), args...).Scan(&total, &tested)

	pct := 0.0
	if total > 0 {
		pct = float64(tested) / float64(total) * 100
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "## Coverage Report\n\n")
	if pathFilter != "" {
		fmt.Fprintf(&sb, "Filter: `%s`\n\n", pathFilter)
	}
	fmt.Fprintf(&sb, "**Function coverage:** %d / %d (%.1f%%)\n\n", tested, total, pct)

	// Severity distribution
	sevRows, _ := sql.Query(`
		SELECT severity, COUNT(*) FROM sentinel_findings
		GROUP BY severity
		ORDER BY CASE severity WHEN 'critical' THEN 1 WHEN 'high' THEN 2 WHEN 'medium' THEN 3 ELSE 4 END
	`)
	defer sevRows.Close()
	fmt.Fprintf(&sb, "### Findings by severity\n\n")
	fmt.Fprintf(&sb, "| Severity | Count |\n|---|---|\n")
	for sevRows.Next() {
		var sev string
		var cnt int
		sevRows.Scan(&sev, &cnt)
		fmt.Fprintf(&sb, "| %s | %d |\n", sev, cnt)
	}

	// Top 10 untested
	top, _ := sql.Query(`
		SELECT f.message, f.risk_score, f.blast_radius, f.path
		FROM sentinel_findings f
		WHERE f.kind='untested'
		ORDER BY f.risk_score DESC, f.blast_radius DESC
		LIMIT 10
	`)
	defer top.Close()
	fmt.Fprintf(&sb, "\n### Top 10 untested by risk\n\n")
	fmt.Fprintf(&sb, "| Symbol | Risk | BlastRadius | Path |\n|---|---|---|---|\n")
	for top.Next() {
		var msg, path string
		var rs float64
		var br int
		top.Scan(&msg, &rs, &br, &path)
		fmt.Fprintf(&sb, "| %s | %.1f | %d | %s |\n", msg, rs, br, path)
	}

	return mcp.NewToolResultText(sb.String()), nil
}

// ---------- untested_symbols ----------

func untestedSymbolsTool(db *store.DB) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("untested_symbols",
		mcp.WithDescription("List functions/methods never reached from any test, sorted by Blast Radius risk score."),
		mcp.WithNumber("min_risk_score", mcp.Description("Only return symbols with risk_score >= this value (default 0)")),
		mcp.WithString("kind", mcp.Description("Filter by kind: 'func' or 'method' (default: both)")),
		mcp.WithNumber("limit", mcp.Description("Max results (default 50)")),
	)
	return t, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		minRisk := req.GetFloat("min_risk_score", 0)
		kind := req.GetString("kind", "")
		limit := req.GetInt("limit", 50)
		if limit <= 0 {
			limit = 50
		}
		return untestedSymbols(db.SQL(), minRisk, kind, limit)
	}
}

func untestedSymbols(sq *sql.DB, minRisk float64, kind string, limit int) (*mcp.CallToolResult, error) {
	where := []string{"f.kind='untested'", fmt.Sprintf("f.risk_score >= %.2f", minRisk)}
	args := []interface{}{}
	if kind != "" {
		where = append(where, "s.kind=?")
		args = append(args, kind)
	}
	args = append(args, limit)

	rows, err := sq.Query(fmt.Sprintf(`
		SELECT s.name, s.kind, f.severity, f.risk_score, f.blast_radius, f.path, f.line
		FROM sentinel_findings f
		JOIN symbols s ON s.id=f.symbol_id
		WHERE %s
		ORDER BY f.risk_score DESC, f.blast_radius DESC
		LIMIT ?
	`, strings.Join(where, " AND ")), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sb strings.Builder
	fmt.Fprintf(&sb, "## Untested Symbols\n\n")
	fmt.Fprintf(&sb, "| Name | Kind | Severity | Risk | BlastRadius | Location |\n|---|---|---|---|---|---|\n")
	count := 0
	for rows.Next() {
		var name, symKind, sev, path string
		var rs float64
		var br, line int
		rows.Scan(&name, &symKind, &sev, &rs, &br, &path, &line)
		fmt.Fprintf(&sb, "| `%s` | %s | %s | %.1f | %d | %s:%d |\n", name, symKind, sev, rs, br, path, line)
		count++
	}
	if count == 0 {
		fmt.Fprintf(&sb, "_No untested symbols found matching criteria._\n")
	}
	return mcp.NewToolResultText(sb.String()), nil
}

// ---------- shallow_tests ----------

func shallowTestsTool(db *store.DB) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("shallow_tests",
		mcp.WithDescription("List functions tested only on the happy path (no error branch tested). Dangerous to modify."),
		mcp.WithNumber("limit", mcp.Description("Max results (default 50)")),
	)
	return t, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		limit := req.GetInt("limit", 50)
		if limit <= 0 {
			limit = 50
		}
		return shallowTests(db.SQL(), limit)
	}
}

func shallowTests(sq *sql.DB, limit int) (*mcp.CallToolResult, error) {
	rows, err := sq.Query(`
		SELECT s.name, f.severity, f.risk_score, f.blast_radius, f.path, f.line, f.message
		FROM sentinel_findings f
		JOIN symbols s ON s.id=f.symbol_id
		WHERE f.kind IN ('happy_path_only','shallow_coverage')
		ORDER BY f.risk_score DESC, f.blast_radius DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sb strings.Builder
	fmt.Fprintf(&sb, "## Shallow Tests\n\n")
	fmt.Fprintf(&sb, "Functions with weak test coverage (happy path only or very indirect):\n\n")
	fmt.Fprintf(&sb, "| Name | Severity | Risk | BlastRadius | Issue | Location |\n|---|---|---|---|---|---|\n")
	count := 0
	for rows.Next() {
		var name, sev, path, msg string
		var rs float64
		var br, line int
		rows.Scan(&name, &sev, &rs, &br, &path, &line, &msg)
		fmt.Fprintf(&sb, "| `%s` | %s | %.1f | %d | %s | %s:%d |\n", name, sev, rs, br, msg, path, line)
		count++
	}
	if count == 0 {
		fmt.Fprintf(&sb, "_No shallow coverage issues found._\n")
	}
	return mcp.NewToolResultText(sb.String()), nil
}

// ---------- generate_test_plan ----------

func generateTestPlanTool(db *store.DB) (mcp.Tool, server.ToolHandlerFunc) {
	t := mcp.NewTool("generate_test_plan",
		mcp.WithDescription("For a given symbol, describe what to test: existing tests, error cases to add, suggested test structure."),
		mcp.WithString("symbol_qualified", mcp.Required(), mcp.Description("Qualified symbol name, e.g. 'mypackage.MyFunc'")),
	)
	return t, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		sym := req.GetString("symbol_qualified", "")
		if sym == "" {
			return mcp.NewToolResultError("symbol_qualified is required"), nil
		}
		return generateTestPlan(db.SQL(), sym)
	}
}

func generateTestPlan(sq *sql.DB, symbolQualified string) (*mcp.CallToolResult, error) {
	// Split package.Name if provided.
	parts := strings.SplitN(symbolQualified, ".", 2)
	nameFilter := parts[len(parts)-1]

	var symID int64
	var symName, symKind, path string
	var line int
	err := sq.QueryRow(`
		SELECT s.id, s.name, s.kind, f2.path, COALESCE(s.line,0)
		FROM symbols s
		JOIN files f2 ON f2.id=s.file_id
		WHERE s.name=? AND s.kind IN ('func','method')
		LIMIT 1
	`, nameFilter).Scan(&symID, &symName, &symKind, &path, &line)
	if err == sql.ErrNoRows {
		return mcp.NewToolResultError(fmt.Sprintf("symbol %q not found in DB", symbolQualified)), nil
	}
	if err != nil {
		return nil, err
	}

	// Coverage info.
	var isTested, direct, indirect, depth int
	var hasErrorTest int
	var qualScore float64
	sq.QueryRow(`
		SELECT is_tested, direct_tests, indirect_tests, min_depth, has_error_test, quality_score
		FROM sentinel_coverage WHERE symbol_id=?
	`, symID).Scan(&isTested, &direct, &indirect, &depth, &hasErrorTest, &qualScore)

	// Existing findings for this symbol.
	fRows, _ := sq.Query(`SELECT kind, severity, message FROM sentinel_findings WHERE symbol_id=?`, symID)
	defer fRows.Close()

	var sb strings.Builder
	fmt.Fprintf(&sb, "## Test Plan: `%s`\n\n", symbolQualified)
	fmt.Fprintf(&sb, "**Location:** %s:%d\n", path, line)
	fmt.Fprintf(&sb, "**Kind:** %s\n\n", symKind)

	fmt.Fprintf(&sb, "### Coverage Status\n\n")
	if isTested == 1 {
		fmt.Fprintf(&sb, "- Tested: YES (direct=%d, indirect=%d, min_depth=%d)\n", direct, indirect, depth)
		fmt.Fprintf(&sb, "- Error path tested: %s\n", boolStr(hasErrorTest == 1))
		fmt.Fprintf(&sb, "- Quality score: %.0f/100\n\n", qualScore)
	} else {
		fmt.Fprintf(&sb, "- **NOT TESTED** — no test reaches this function\n\n")
	}

	fmt.Fprintf(&sb, "### Issues Found\n\n")
	any := false
	for fRows.Next() {
		var kind, sev, msg string
		fRows.Scan(&kind, &sev, &msg)
		fmt.Fprintf(&sb, "- [%s] **%s**: %s\n", sev, kind, msg)
		any = true
	}
	if !any {
		fmt.Fprintf(&sb, "_No issues detected._\n")
	}

	fmt.Fprintf(&sb, "\n### Suggested Test Cases\n\n")
	fmt.Fprintf(&sb, "1. **Happy path** — call with valid input, assert expected output\n")
	fmt.Fprintf(&sb, "2. **Nil/zero input** — ensure graceful handling or documented panic\n")
	fmt.Fprintf(&sb, "3. **Error path** — if function returns error, force an error condition and assert `err != nil`\n")
	fmt.Fprintf(&sb, "4. **Edge cases** — empty slice, boundary values, concurrent calls if applicable\n")
	fmt.Fprintf(&sb, "\n> Use table-driven tests (`t.Run`) to cover multiple cases cleanly.\n")

	return mcp.NewToolResultText(sb.String()), nil
}

func boolStr(b bool) string {
	if b {
		return "YES"
	}
	return "NO"
}
