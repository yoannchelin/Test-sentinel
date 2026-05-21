package findings

import (
	"fmt"
	"strings"

	"github.com/sentinel/sentinel/internal/coverage"
	"github.com/sentinel/sentinel/internal/quality"
	"github.com/sentinel/sentinel/internal/risk"
	"github.com/sentinel/sentinel/internal/store"
)

// Generate produces findings from coverage + quality results and blast risk.
func Generate(
	syms []store.Symbol,
	cov []coverage.Result,
	qual map[int64]quality.SymbolQuality,
	riskIdx *risk.Index,
) []store.FindingRow {
	// Index coverage by symbol ID.
	covByID := make(map[int64]coverage.Result, len(cov))
	for _, c := range cov {
		covByID[c.SymbolID] = c
	}

	// Index symbols by ID.
	symByID := make(map[int64]store.Symbol, len(syms))
	for _, s := range syms {
		symByID[s.ID] = s
	}

	var findings []store.FindingRow

	for _, sym := range syms {
		// Skip test helpers themselves.
		if sym.IsTest {
			continue
		}
		// Skip non-exported symbols that are very small helpers (name all lowercase).
		// We still report them if they have a high risk score.

		c := covByID[sym.ID]
		q := qual[sym.ID]
		riskScore, blastRadius := riskIdx.Score(sym.ID)

		// Level 1: untested
		if !c.IsTested {
			sev := severityUntested(riskScore, blastRadius)
			findings = append(findings, store.FindingRow{
				SymbolID:    sym.ID,
				Kind:        "untested",
				Severity:    sev,
				RiskScore:   riskScore,
				BlastRadius: blastRadius,
				Message:     fmt.Sprintf("%s is never reached from any test", qualifiedName(sym)),
				Path:        sym.Path,
				Line:        sym.Line,
			})
			continue
		}

		// Level 2: shallow coverage (only indirectly tested, deep)
		if c.DirectTests == 0 && c.IndirectTests > 0 && c.MinDepth >= 3 {
			findings = append(findings, store.FindingRow{
				SymbolID:    sym.ID,
				Kind:        "shallow_coverage",
				Severity:    severityShallow(riskScore),
				RiskScore:   riskScore,
				BlastRadius: blastRadius,
				Message:     fmt.Sprintf("%s is only reached transitively (depth %d, no direct test)", qualifiedName(sym), c.MinDepth),
				Path:        sym.Path,
				Line:        sym.Line,
			})
		}

		// Level 3: happy path only (no error branch tested)
		if q.HasErrorTest == false && returnsError(sym) {
			findings = append(findings, store.FindingRow{
				SymbolID:    sym.ID,
				Kind:        "happy_path_only",
				Severity:    severityHappyPath(riskScore),
				RiskScore:   riskScore,
				BlastRadius: blastRadius,
				Message:     fmt.Sprintf("%s returns error but no test checks err != nil", qualifiedName(sym)),
				Path:        sym.Path,
				Line:        sym.Line,
			})
		}

		// Level 4: no assertions
		if q.NoAssertions && c.DirectTests > 0 {
			findings = append(findings, store.FindingRow{
				SymbolID:    sym.ID,
				Kind:        "no_assertions",
				Severity:    "low",
				RiskScore:   riskScore,
				BlastRadius: blastRadius,
				Message:     fmt.Sprintf("%s is tested but tests have no assertions", qualifiedName(sym)),
				Path:        sym.Path,
				Line:        sym.Line,
			})
		}
	}

	return findings
}

func qualifiedName(s store.Symbol) string {
	if s.Package != "" {
		return s.Package + "." + s.Name
	}
	return s.Name
}

// returnsError is a heuristic: function names containing common error-return patterns.
// A proper implementation would inspect the AST return types.
func returnsError(s store.Symbol) bool {
	name := strings.ToLower(s.Name)
	errorHints := []string{"get", "fetch", "load", "save", "write", "read", "open", "close",
		"parse", "decode", "encode", "create", "delete", "update", "exec", "run", "connect", "send", "recv"}
	for _, h := range errorHints {
		if strings.Contains(name, h) {
			return true
		}
	}
	return false
}

func severityUntested(risk float64, blast int) string {
	if risk >= 70 || blast >= 20 {
		return "critical"
	}
	if risk >= 40 || blast >= 10 {
		return "high"
	}
	if risk >= 15 || blast >= 3 {
		return "medium"
	}
	return "low"
}

func severityShallow(risk float64) string {
	if risk >= 60 {
		return "high"
	}
	if risk >= 30 {
		return "medium"
	}
	return "low"
}

func severityHappyPath(risk float64) string {
	if risk >= 50 {
		return "high"
	}
	if risk >= 20 {
		return "medium"
	}
	return "low"
}
