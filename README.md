# Test Sentinel

An MCP server that analyzes the **real** test coverage quality of a Go repository — not just the percentage shown by `go test -cover`, but semantic quality: which critical functions are untested, which error paths are never exercised, which tests only cover the happy path.

Results are cross-referenced with [Blast Radius](https://github.com/yoannchl/blast-radius) to prioritize findings: *"this untested function has a blast radius of 40 — it's urgent"*.

Everything runs **locally**, **without an LLM**, **without a paid API**. Pure static analysis + SQL.

---

## Ecosystem

Test Sentinel is the **3rd agent** in the ecosystem. It depends on:

| Agent | Role | What Sentinel reads |
|---|---|---|
| **Git Archaeologist** | Code source of truth | `symbols`, `edges`, `files` — the full call graph |
| **Blast Radius** | Impact + risk scores | `blast_metrics.risk_score` — to prioritize coverage gaps |

Sentinel never writes to other agents' tables. It adds its own `sentinel_*` prefixed tables.

---

## What it detects

| Level | What | How |
|---|---|---|
| 1 | **Untested functions** — never called from any test file | Call graph edges from `Test*` functions |
| 2 | **Shallowly tested functions** — only reached transitively, deep in the call chain | BFS from tests via the call graph |
| 3 | **Happy-path-only tests** — function returns `error` but no test checks `err != nil` | AST analysis of `_test.go` files |
| 4 | **Low-quality tests** — no assertions, only testing getters/setters | AST analysis for `t.Error`, `t.Fatal`, `require.*`, `assert.*` |

---

## MCP Tools

| Tool | Description |
|---|---|
| `coverage_report` | Global view: % functions tested, severity distribution, top 10 untested by risk |
| `untested_symbols` | List of untested functions sorted by Blast risk score |
| `shallow_tests` | Functions tested only on the happy path — most dangerous to modify |
| `generate_test_plan` | For a given symbol: what to test, which error cases to cover, which tests already exist |

---

## Prerequisites

Requires a repo already indexed by Git Archaeologist, with Blast Radius metrics computed:

```bash
archaeo index --repo /path/to/repo
blast metrics --repo /path/to/repo
blast tests --repo /path/to/repo   # optional — enables risk weighting
```

---

## Installation

```bash
git clone https://github.com/yoannchl/test-sentinel
cd test-sentinel
make build
```

Binaries are written to `bin/`.

---

## Usage

### CLI

```bash
# Analyze repo and write sentinel_* tables
sentinel scan --repo /path/to/repo

# Print coverage report
sentinel report --repo /path/to/repo

# List critical findings
sentinel findings --repo /path/to/repo --severity critical
```

### MCP Server

```bash
sentinel-mcp --repo /path/to/repo
```

Claude Desktop config:

```json
{
  "mcpServers": {
    "sentinel": {
      "command": "/absolute/path/bin/sentinel-mcp",
      "args": ["--repo", "/absolute/path/to/repo"]
    }
  }
}
```

---

## Development

```bash
make build   # compile both binaries
make test    # run all tests
make lint    # go vet
make clean   # remove bin/
```

**Stack:** Go · SQLite (`modernc.org/sqlite`) · [mcp-go](https://github.com/mark3labs/mcp-go)
