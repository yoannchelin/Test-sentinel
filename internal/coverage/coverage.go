package coverage

import (
	"strings"

	"github.com/sentinel/sentinel/internal/store"
)


// Result holds computed coverage for a single symbol.
type Result struct {
	SymbolID      int64
	IsTested      bool
	DirectTests   int
	IndirectTests int
	MinDepth      int
}

// Compute runs BFS from every test function through the call graph and returns
// a coverage result for every func/method symbol in syms.
// It uses blast_test_map if provided (non-nil), otherwise does its own BFS.
func Compute(syms []store.Symbol, edges []store.Edge, blastMap map[int64]bool) []Result {
	// Build adjacency: caller → []callee.
	adj := make(map[int64][]int64, len(edges))
	for _, e := range edges {
		adj[e.FromID] = append(adj[e.FromID], e.ToID)
	}

	// Index symbols by ID.
	byID := make(map[int64]*store.Symbol, len(syms))
	for i := range syms {
		byID[syms[i].ID] = &syms[i]
	}

	// Identify test entry points: funcs in test files, language-aware.
	var testIDs []int64
	for _, s := range syms {
		if s.IsTest && isTestEntry(s) {
			testIDs = append(testIDs, s.ID)
		}
	}

	// If blast_test_map is available, use it for indirect coverage, then only
	// compute direct-test counts ourselves.
	if blastMap != nil {
		return computeWithBlastMap(syms, adj, testIDs, blastMap)
	}

	return computeBFS(syms, adj, testIDs)
}

// isTestEntry returns true if a symbol is a test entry point.
// Logic is language-specific.
func isTestEntry(s store.Symbol) bool {
	switch s.Language {
	case "typescript", "javascript":
		// TS/JS test runners use: it, test, describe, beforeEach, afterEach, beforeAll, afterAll
		// Any function in a test file is a potential entry point.
		// We prefer to treat all funcs in test files as entries rather than
		// guessing by name, since anonymous arrow functions are common.
		return true
	default: // go
		return strings.HasPrefix(s.Name, "Test") ||
			strings.HasPrefix(s.Name, "Benchmark") ||
			strings.HasPrefix(s.Name, "Fuzz")
	}
}

// computeBFS does a full BFS from every test function.
func computeBFS(syms []store.Symbol, adj map[int64][]int64, testIDs []int64) []Result {
	// For each non-test func/method, track: direct test callers, min depth, indirect tests.
	type info struct {
		direct   map[int64]bool // test IDs that call this directly
		indirect map[int64]bool // test IDs that reach this transitively (depth > 1)
		minDepth int
	}
	infos := make(map[int64]*info, len(syms))
	for _, s := range syms {
		infos[s.ID] = &info{
			direct:   make(map[int64]bool),
			indirect: make(map[int64]bool),
			minDepth: 999999,
		}
	}

	for _, tid := range testIDs {
		// BFS
		type node struct {
			id    int64
			depth int
		}
		visited := map[int64]bool{tid: true}
		queue := []node{{tid, 0}}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, next := range adj[cur.id] {
				if visited[next] {
					continue
				}
				visited[next] = true
				if inf, ok := infos[next]; ok {
					depth := cur.depth + 1
					if depth == 1 {
						inf.direct[tid] = true
					} else {
						inf.indirect[tid] = true
					}
					if depth < inf.minDepth {
						inf.minDepth = depth
					}
				}
				queue = append(queue, node{next, cur.depth + 1})
			}
		}
	}

	results := make([]Result, 0, len(syms))
	for _, s := range syms {
		inf := infos[s.ID]
		depth := inf.minDepth
		if depth == 999999 {
			depth = 0
		}
		total := len(inf.direct) + len(inf.indirect)
		results = append(results, Result{
			SymbolID:      s.ID,
			IsTested:      total > 0,
			DirectTests:   len(inf.direct),
			IndirectTests: len(inf.indirect),
			MinDepth:      depth,
		})
	}
	return results
}

// computeWithBlastMap uses blast_test_map for indirect coverage but still
// computes direct test counts via a single-hop scan.
func computeWithBlastMap(syms []store.Symbol, adj map[int64][]int64, testIDs []int64, blastMap map[int64]bool) []Result {
	// Count direct test callers per symbol.
	directCount := make(map[int64]int, len(syms))
	for _, tid := range testIDs {
		for _, callee := range adj[tid] {
			directCount[callee]++
		}
	}

	results := make([]Result, 0, len(syms))
	for _, s := range syms {
		direct := directCount[s.ID]
		inBlast := blastMap[s.ID]
		depth := 0
		if direct > 0 {
			depth = 1
		} else if inBlast {
			depth = 2 // at least 2 hops
		}
		results = append(results, Result{
			SymbolID:      s.ID,
			IsTested:      direct > 0 || inBlast,
			DirectTests:   direct,
			IndirectTests: btoi(inBlast && direct == 0),
			MinDepth:      depth,
		})
	}
	return results
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
