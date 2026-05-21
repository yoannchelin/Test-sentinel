package risk

import "github.com/sentinel/sentinel/internal/store"

// Index holds blast metrics keyed by symbol ID.
type Index struct {
	metrics map[int64]store.BlastMetric
}

// Build creates an Index from a slice of BlastMetric rows.
func Build(rows []store.BlastMetric) *Index {
	m := make(map[int64]store.BlastMetric, len(rows))
	for _, r := range rows {
		m[r.SymbolID] = r
	}
	return &Index{metrics: m}
}

// Score returns the risk score and blast radius for a symbol (0 if absent).
func (idx *Index) Score(symbolID int64) (riskScore float64, blastRadius int) {
	if m, ok := idx.metrics[symbolID]; ok {
		return m.RiskScore, m.TransitiveIn
	}
	return 0, 0
}

// HasData returns true if any blast metrics were loaded.
func (idx *Index) HasData() bool { return len(idx.metrics) > 0 }
