package coverage

import (
	"path/filepath"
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
// implEdges are 'implements' edges used to infer coverage of interface methods.
// blastMap, if non-nil, skips the BFS and uses blast_test_map for indirect coverage.
func Compute(syms []store.Symbol, edges []store.Edge, implEdges []store.Edge, blastMap map[int64]bool) []Result {
	// Build call adjacency: caller → []callee.
	adj := make(map[int64][]int64, len(edges))
	for _, e := range edges {
		adj[e.FromID] = append(adj[e.FromID], e.ToID)
	}

	// Identify test entry points: funcs in test files, language-aware.
	var testIDs []int64
	for _, s := range syms {
		if s.IsTest && isTestEntry(s) {
			testIDs = append(testIDs, s.ID)
		}
	}

	var results []Result
	if blastMap != nil {
		results = computeWithBlastMap(syms, adj, testIDs, blastMap)
	} else {
		results = computeBFS(syms, adj, testIDs)
	}

	// Bug 1 fix: infer coverage of interface methods from concrete implementors.
	return applyInterfaceInference(results, implEdges)
}

// isTestEntry returns true if a symbol should be used as a BFS entry point.
func isTestEntry(s store.Symbol) bool {
	switch s.Language {
	case "typescript", "javascript":
		// Bug 2 fix: don't treat testutils/helpers as entry points.
		// Only treat functions in actual test files (*.test.*, *.spec.*) OR
		// named like known test-runner functions.
		return isTSTestFile(s.Path) || isTSRunnerName(s.Name)
	default: // go
		// _test.go files may contain helpers (setupDB, newMock…) — only Test*/Benchmark*/Fuzz*.
		return strings.HasPrefix(s.Name, "Test") ||
			strings.HasPrefix(s.Name, "Benchmark") ||
			strings.HasPrefix(s.Name, "Fuzz")
	}
}

func isTSTestFile(path string) bool {
	base := filepath.Base(path)
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

func isTSRunnerName(name string) bool {
	switch name {
	case "it", "test", "describe", "suite",
		"beforeEach", "afterEach", "beforeAll", "afterAll",
		"xdescribe", "xit", "xtest", "fdescribe", "fit", "ftest":
		return true
	}
	return false
}

// applyInterfaceInference marks interface methods as tested if at least one
// of their concrete implementors is tested. Edges have src=concrete, dst=interface.
func applyInterfaceInference(results []Result, implEdges []store.Edge) []Result {
	if len(implEdges) == 0 {
		return results
	}

	// implementors[interfaceMethodID] = []concreteMethodIDs
	implementors := make(map[int64][]int64, len(implEdges))
	for _, e := range implEdges {
		implementors[e.ToID] = append(implementors[e.ToID], e.FromID)
	}

	// Index results for O(1) lookup.
	byID := make(map[int64]*Result, len(results))
	for i := range results {
		byID[results[i].SymbolID] = &results[i]
	}

	for i := range results {
		r := &results[i]
		if r.IsTested {
			continue
		}
		impls, ok := implementors[r.SymbolID]
		if !ok {
			continue
		}
		for _, implID := range impls {
			if implR, ok := byID[implID]; ok && implR.IsTested {
				r.IsTested = true
				r.IndirectTests = implR.DirectTests + implR.IndirectTests
				// Interface hop adds one level of indirection.
				if implR.MinDepth > 0 {
					r.MinDepth = implR.MinDepth + 1
				}
				break
			}
		}
	}
	return results
}

func computeBFS(syms []store.Symbol, adj map[int64][]int64, testIDs []int64) []Result {
	type info struct {
		direct   map[int64]bool
		indirect map[int64]bool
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

func computeWithBlastMap(syms []store.Symbol, adj map[int64][]int64, testIDs []int64, blastMap map[int64]bool) []Result {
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
			depth = 2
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
