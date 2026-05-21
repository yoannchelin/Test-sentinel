package quality

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/sentinel/sentinel/internal/store"
)

// SymbolQuality holds AST-derived quality signals for a symbol.
type SymbolQuality struct {
	SymbolID     int64
	HasErrorTest bool // at least one test checks err != nil for this symbol
	NoAssertions bool // tests that call this symbol never assert anything
}

// Analyze parses test files in the repo root and returns quality signals.
// It dispatches to Go (AST) or TypeScript (regex) analysis based on the
// languages present in syms.
func Analyze(repoRoot string, syms []store.Symbol) (map[int64]SymbolQuality, error) {
	// Partition symbols by language.
	hasGo, hasTS := false, false
	for _, s := range syms {
		switch s.Language {
		case "typescript", "javascript":
			hasTS = true
		default:
			hasGo = true
		}
	}

	result := make(map[int64]SymbolQuality)

	if hasGo {
		goResult, err := analyzeGo(repoRoot, syms)
		if err != nil {
			return nil, err
		}
		for id, q := range goResult {
			result[id] = q
		}
	}

	if hasTS {
		tsResult, err := analyzeTS(repoRoot, syms)
		if err != nil {
			return nil, err
		}
		for id, q := range tsResult {
			result[id] = q
		}
	}

	return result, nil
}

// analyzeGo parses _test.go files with the Go AST parser.
func analyzeGo(repoRoot string, syms []store.Symbol) (map[int64]SymbolQuality, error) {
	testFiles, err := findTestFiles(repoRoot)
	if err != nil {
		return nil, err
	}

	fset := token.NewFileSet()
	var files []*ast.File
	for _, tf := range testFiles {
		f, err := parser.ParseFile(fset, tf, nil, 0)
		if err != nil {
			continue
		}
		files = append(files, f)
	}

	nameIdx := make(map[string]int64, len(syms))
	for _, s := range syms {
		nameIdx[s.Name] = s.ID
		if s.Package != "" {
			nameIdx[s.Package+"."+s.Name] = s.ID
		}
	}

	result := make(map[int64]SymbolQuality)
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if !isTestFunc(fn.Name.Name) {
				continue
			}
			analyzeTestFunc(fn, nameIdx, result)
		}
	}
	return result, nil
}

func isTestFunc(name string) bool {
	return strings.HasPrefix(name, "Test") ||
		strings.HasPrefix(name, "Benchmark") ||
		strings.HasPrefix(name, "Fuzz")
}

// analyzeTestFunc walks the AST of a single test function and records signals.
func analyzeTestFunc(fn *ast.FuncDecl, nameIdx map[string]int64, out map[int64]SymbolQuality) {
	hasAssertions := false
	calledSymbols := map[int64]bool{}
	checksError := map[int64]bool{}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			// Record assertion calls (t.Error, t.Fatal, require.*, assert.*)
			if isAssertion(node) {
				hasAssertions = true
			}
			// Record which symbols are called.
			if id, ok := calledSymbolID(node, nameIdx); ok {
				calledSymbols[id] = true
			}
		case *ast.IfStmt:
			// Look for `if err != nil` patterns and trace back to last call.
			if isErrCheck(node) {
				// Mark all symbols called so far as having error-path tests.
				for id := range calledSymbols {
					checksError[id] = true
				}
			}
		}
		return true
	})

	for id := range calledSymbols {
		prev := out[id]
		prev.SymbolID = id
		if checksError[id] {
			prev.HasErrorTest = true
		}
		if !hasAssertions {
			prev.NoAssertions = true
		}
		out[id] = prev
	}
}

// isAssertion returns true if the call looks like a test assertion.
func isAssertion(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := sel.Sel.Name
	assertNames := map[string]bool{
		"Error": true, "Errorf": true,
		"Fatal": true, "Fatalf": true,
		"Fail": true, "FailNow": true,
		"Log": true,
		// testify
		"Equal": true, "NotEqual": true, "Nil": true, "NotNil": true,
		"NoError": true, "True": true, "False": true,
		"Require": true, "Assert": true,
	}
	return assertNames[name]
}

// calledSymbolID extracts the symbol ID for a call expression if we can match it.
func calledSymbolID(call *ast.CallExpr, nameIdx map[string]int64) (int64, bool) {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		if id, ok := nameIdx[fn.Name]; ok {
			return id, true
		}
	case *ast.SelectorExpr:
		if id, ok := nameIdx[fn.Sel.Name]; ok {
			return id, true
		}
	}
	return 0, false
}

// isErrCheck returns true for `if err != nil { ... }` pattern.
func isErrCheck(stmt *ast.IfStmt) bool {
	bin, ok := stmt.Cond.(*ast.BinaryExpr)
	if !ok {
		return false
	}
	if bin.Op.String() != "!=" {
		return false
	}
	ident, ok := bin.X.(*ast.Ident)
	if !ok {
		return false
	}
	_, isNil := bin.Y.(*ast.Ident)
	return strings.HasSuffix(ident.Name, "err") || ident.Name == "e" || isNil
}

func findTestFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "vendor" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(path, "_test.go") {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}
