package quality

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sentinel/sentinel/internal/store"
)

var (
	// Calls: functionName( or methodName(
	reCall = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)

	// Assertions: expect(...), assert.*, chai.*
	reAssert = regexp.MustCompile(`\b(expect|assert|chai|should)\b`)

	// Error-path checks: .rejects, .toThrow, .toThrowError, try/catch, catch(
	reErrorPath = regexp.MustCompile(`\.rejects\b|\.toThrow\b|\.toThrowError\b|\bcatch\s*\(|\bthrows?\b`)
)

// analyzeTS scans TypeScript/JavaScript test files and returns quality signals.
func analyzeTS(repoRoot string, syms []store.Symbol) (map[int64]SymbolQuality, error) {
	testFiles, err := findTSTestFiles(repoRoot)
	if err != nil {
		return nil, err
	}

	// Name → symbol ID index.
	nameIdx := make(map[string]int64, len(syms))
	for _, s := range syms {
		nameIdx[s.Name] = s.ID
		if s.Package != "" {
			nameIdx[s.Package+"."+s.Name] = s.ID
		}
	}

	result := make(map[int64]SymbolQuality)

	for _, tf := range testFiles {
		if err := analyzeTSFile(tf, nameIdx, result); err != nil {
			continue // skip unreadable files
		}
	}
	return result, nil
}

func analyzeTSFile(path string, nameIdx map[string]int64, out map[int64]SymbolQuality) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	hasAssertions := false
	hasErrorPath := false
	calledIDs := map[int64]bool{}

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()

		if reAssert.MatchString(line) {
			hasAssertions = true
		}
		if reErrorPath.MatchString(line) {
			hasErrorPath = true
		}

		// Find all function calls on this line and match to known symbols.
		for _, match := range reCall.FindAllStringSubmatch(line, -1) {
			name := match[1]
			if id, ok := nameIdx[name]; ok {
				calledIDs[id] = true
			}
		}
	}

	for id := range calledIDs {
		prev := out[id]
		prev.SymbolID = id
		if hasErrorPath {
			prev.HasErrorTest = true
		}
		if !hasAssertions {
			prev.NoAssertions = true
		}
		out[id] = prev
	}
	return scanner.Err()
}

func findTSTestFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "node_modules" || name == "vendor" || name == ".git" || name == "dist" || name == "build" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		ext := filepath.Ext(name)
		if (ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".jsx") &&
			(strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") ||
				strings.HasSuffix(filepath.Dir(path), "__tests__") ||
				strings.Contains(path, "/__tests__/") || strings.Contains(path, "/test/")) {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}
