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
// Uses a sequential statement walker so that `if err != nil` is attributed only
// to the most-recently-called production symbol, not to all symbols seen so far.
func analyzeTestFunc(fn *ast.FuncDecl, nameIdx map[string]int64, out map[int64]SymbolQuality) {
	w := &stmtWalker{
		nameIdx:       nameIdx,
		calledSymbols: make(map[int64]bool),
		checksError:   make(map[int64]bool),
	}
	w.walkBlock(fn.Body)

	for id := range w.calledSymbols {
		prev := out[id]
		prev.SymbolID = id
		if w.checksError[id] {
			prev.HasErrorTest = true
		}
		if !w.hasAssertions {
			prev.NoAssertions = true
		}
		out[id] = prev
	}
}

// stmtWalker walks statements sequentially, tracking the last production call
// so that `if err != nil` checks are attributed to the correct symbol.
type stmtWalker struct {
	nameIdx       map[string]int64
	calledSymbols map[int64]bool
	checksError   map[int64]bool
	hasAssertions bool
	lastCalled    int64 // ID of the most-recently-seen production call
}

func (w *stmtWalker) walkBlock(block *ast.BlockStmt) {
	if block == nil {
		return
	}
	for _, stmt := range block.List {
		w.walkStmt(stmt)
	}
}

func (w *stmtWalker) walkStmt(stmt ast.Stmt) {
	switch s := stmt.(type) {
	case *ast.ExprStmt:
		w.walkExpr(s.X)
	case *ast.AssignStmt:
		for _, rhs := range s.Rhs {
			w.walkExpr(rhs)
		}
	case *ast.ReturnStmt:
		for _, r := range s.Results {
			w.walkExpr(r)
		}
	case *ast.IfStmt:
		// Bug 3 fix: attribute error check only to the last called symbol,
		// not to every symbol seen so far.
		if isErrCheck(s) && w.lastCalled != 0 {
			w.checksError[w.lastCalled] = true
		}
		w.walkBlock(s.Body)
		if elseBlock, ok := s.Else.(*ast.BlockStmt); ok {
			w.walkBlock(elseBlock)
		} else if elseIf, ok := s.Else.(*ast.IfStmt); ok {
			w.walkStmt(elseIf)
		}
	case *ast.BlockStmt:
		w.walkBlock(s)
	case *ast.ForStmt:
		w.walkBlock(s.Body)
	case *ast.RangeStmt:
		w.walkBlock(s.Body)
	case *ast.SwitchStmt:
		w.walkBlock(s.Body)
	case *ast.TypeSwitchStmt:
		w.walkBlock(s.Body)
	case *ast.SelectStmt:
		w.walkBlock(s.Body)
	case *ast.CaseClause:
		for _, bodyStmt := range s.Body {
			w.walkStmt(bodyStmt)
		}
	case *ast.CommClause:
		for _, bodyStmt := range s.Body {
			w.walkStmt(bodyStmt)
		}
	}
}

func (w *stmtWalker) walkExpr(expr ast.Expr) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return
	}
	if isAssertion(call) {
		w.hasAssertions = true
	}
	if id, ok2 := calledSymbolID(call, w.nameIdx); ok2 {
		w.calledSymbols[id] = true
		w.lastCalled = id
	}
	// Recurse into function literal arguments (t.Run subtests, gomock.Do, etc.)
	// Save and restore lastCalled so the subtest scope doesn't bleed back.
	for _, arg := range call.Args {
		if lit, ok2 := arg.(*ast.FuncLit); ok2 {
			prev := w.lastCalled
			w.walkBlock(lit.Body)
			w.lastCalled = prev
		}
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
// Bug 3 fix: right-hand side must specifically be the identifier `nil`,
// not just any identifier.
func isErrCheck(stmt *ast.IfStmt) bool {
	bin, ok := stmt.Cond.(*ast.BinaryExpr)
	if !ok {
		return false
	}
	if bin.Op.String() != "!=" {
		return false
	}
	lhs, ok := bin.X.(*ast.Ident)
	if !ok {
		return false
	}
	rhs, ok := bin.Y.(*ast.Ident)
	if !ok || rhs.Name != "nil" {
		return false
	}
	return strings.HasSuffix(lhs.Name, "err") || lhs.Name == "e"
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
