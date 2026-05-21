# CLAUDE.md — Test Sentinel

> Briefing pour reprendre ce projet dans une nouvelle session Claude ou Claude Code.
> Lis ce fichier **en entier** avant d'écrire la moindre ligne.

---

## 1. Le projet en une phrase

**Test Sentinel** est un **serveur MCP** qui analyse la qualité *réelle* de la couverture de tests d'un repo Go — pas le pourcentage affiché par `go test -cover`, mais la qualité sémantique : quelles fonctions critiques sont non testées, quels chemins d'erreur ne sont jamais exercés, quels tests ne testent que le happy path. Il croise ses résultats avec Blast Radius pour prioriser : *"cette fonction non testée a un blast radius de 40 — c'est urgent"*.

Tout tourne **en local**, **sans LLM**, **sans API payante**. C'est de l'analyse statique + SQL.

---

## 2. Relation avec l'écosystème

Test Sentinel est le **3e agent** de l'écosystème. Il dépend de :

| Agent | Rôle | Ce que Test Sentinel lit |
|---|---|---|
| **Git Archaeologist** | Source de vérité du code | `symbols`, `edges`, `files` — le call graph complet |
| **Blast Radius** | Impact + risk scores | `blast_metrics.risk_score` — pour prioriser les trous de coverage |

Il **n'écrit jamais** dans les tables des autres. Il ajoute ses propres tables préfixées `sentinel_*`.

Contract avec Git Archaeologist :
- Lit `symbols` (kind='func', 'method'), `edges` (relation='calls'), `files` (is_test, path)
- Suppose que les fichiers `_test.go` sont marqués `is_test=1`
- Suppose que les fonctions de test ont `name LIKE 'Test%' OR 'Benchmark%' OR 'Fuzz%'`

Contract avec Blast Radius (optionnel — fonctionne sans) :
- Lit `blast_metrics.risk_score` et `blast_metrics.transitive_in` pour pondérer les résultats
- Si `blast_metrics` est vide, le sentinel fonctionne mais sans risk weighting

---

## 3. Décisions architecturales

| Décision | Raison |
|---|---|
| **Analyse statique pure, pas `go test -coverprofile`** | Le coverage d'exécution nécessite de compiler + runner les tests. L'analyse statique via le call graph est instantanée et marche sans environnement de test fonctionnel. |
| **Tables `sentinel_*` dans la DB partagée** | Même pattern que Blast Radius. Zero infra supplémentaire. |
| **Qualité > quantité** | Une fonction avec 100% de coverage peut être mal testée (que le happy path). On détecte les branches non couvertes via l'AST, pas juste les lignes. |
| **Croisement avec Blast est optionnel** | Test Sentinel est utile seul. Si Blast n'a pas tourné, on sort quand même des résultats, juste non pondérés par le risk score. |
| **Pas de LLM** | Les findings sont déterministes. Le LLM côté client MCP présente, il n'invente pas. |
| **Go uniquement au MVP** | TypeScript = S2, dépend du call graph TS d'Archaeologist. |

---

## 4. Ce que Test Sentinel détecte

### Niveau 1 — Couverture directe (facile)
- Fonctions `kind='func'/'method'` qui ne sont jamais appelées depuis un fichier `is_test=1`
- Test direct = un edge `calls` depuis un `Test*` vers la fonction

### Niveau 2 — Couverture indirecte (via call graph)
- Fonctions atteintes transitively depuis un test (BFS forward depuis chaque test)
- Déjà calculé par Blast Radius dans `blast_test_map` — on le réutilise si disponible

### Niveau 3 — Qualité des tests (AST, plus dur)
- Fonctions testées **uniquement sur le happy path** : le test n'appelle jamais les branches d'erreur
- Proxy : une fonction retourne `error` mais aucun test ne vérifie `err != nil` en sortie
- Détection : parser l'AST des fichiers `_test.go` et chercher les assertions sur les valeurs de retour

### Niveau 4 — Tests de qualité douteuse
- Tests sans assertions (`t.Error`, `t.Fatal`, `require.*`, `assert.*` jamais appelés)
- Tests qui ne testent que des getters/setters (faible valeur)

---

## 5. Schema SQLite (`sentinel_*`)

```sql
-- Coverage par symbole : est-il couvert, comment, à quelle profondeur
CREATE TABLE sentinel_coverage (
    symbol_id     INTEGER PRIMARY KEY,  -- ref symbols.id
    is_tested     INTEGER NOT NULL DEFAULT 0,  -- 1 si atteint depuis au moins 1 test
    direct_tests  INTEGER NOT NULL DEFAULT 0,  -- nb de tests qui l'appellent directement
    indirect_tests INTEGER NOT NULL DEFAULT 0, -- nb de tests qui l'atteignent transitively
    min_depth     INTEGER NOT NULL DEFAULT 0,  -- hop minimum depuis un test
    has_error_test INTEGER NOT NULL DEFAULT 0, -- 1 si au moins un test vérifie err!=nil
    quality_score  REAL NOT NULL DEFAULT 0     -- 0..100
);

-- Findings : problèmes détectés
CREATE TABLE sentinel_findings (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    symbol_id     INTEGER NOT NULL,
    kind          TEXT NOT NULL,  -- 'untested', 'happy_path_only', 'no_assertions', 'shallow_coverage'
    severity      TEXT NOT NULL,  -- 'critical', 'high', 'medium', 'low'
    risk_score    REAL NOT NULL DEFAULT 0,  -- copié depuis blast_metrics si dispo
    blast_radius  INTEGER NOT NULL DEFAULT 0, -- transitive_in depuis blast_metrics
    message       TEXT NOT NULL,
    path          TEXT NOT NULL,
    line          INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_sentinel_findings_sev ON sentinel_findings(severity, risk_score DESC);
CREATE INDEX idx_sentinel_findings_kind ON sentinel_findings(kind);

-- Meta
CREATE TABLE sentinel_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
```

---

## 6. Les 4 outils MCP

Définis dans `internal/mcpserver/server.go`.

| Tool | Input | Output |
|---|---|---|
| `coverage_report` | `path?` (filtre sur un package/fichier) | Vue globale : % fonctions testées, distribution par severity, top 10 untested par risk |
| `untested_symbols` | `min_risk_score?`, `kind?`, `limit?` | Liste des fonctions non testées, triées par risk score Blast |
| `shallow_tests` | `limit?` | Fonctions testées uniquement happy path — les plus dangereuses à modifier |
| `generate_test_plan` | `symbol_qualified` | Pour un symbole donné : quoi tester, quels cas d'erreur couvrir, quels tests existent déjà |

`generate_test_plan` est le seul outil qui **peut appeler Claude API** (optionnel, désactivable) pour générer des suggestions de cas de test. Les 3 autres sont purement déterministes.

---

## 7. Layout du projet

```
cmd/
  sentinel/          CLI : `sentinel scan | report | findings`
  sentinel-mcp/      Binaire MCP stdio
internal/
  store/             Ouvre DB archaeo, ajoute sentinel_*, lit blast_metrics
  coverage/          Calcule la coverage via le call graph (BFS depuis tests)
  quality/           Analyse AST des _test.go : assertions, error checks
  findings/          Agrège coverage + quality → sentinel_findings
  risk/              Croise avec blast_metrics pour pondérer (optionnel)
  mcpserver/         Les 4 outils MCP
```

---

## 8. État initial

**Rien n'est implémenté.** Ce CLAUDE.md est le brief de départ.

Ordre de construction recommandé :
1. `internal/store` — ouvrir DB + tables sentinel_* + lire symbols/edges/files/blast_metrics
2. `internal/coverage` — BFS depuis tests → `sentinel_coverage` (réutilise `blast_test_map` si dispo)
3. `internal/findings` — générer les findings niveau 1 et 2 (untested, shallow)
4. CLI `sentinel scan` + `sentinel report`
5. `internal/mcpserver` — les 3 premiers outils MCP déterministes
6. `internal/quality` — analyse AST (niveau 3 et 4) — le plus complexe, garder pour la fin
7. Outil `generate_test_plan` (optionnel Claude API)

---

## 9. Pièges à anticiper

- **`blast_test_map` peut être vide** — Blast Radius doit avoir tourné `blast tests` au préalable. Dégrader gracieusement : recalculer le BFS soi-même si la table est vide.
- **Les méthodes d'interface ne sont jamais appelées directement** — dans le call graph, c'est l'implémentation concrète qui est appelée. Ne pas conclure qu'une méthode d'interface est non testée juste parce qu'elle n'a pas d'edge direct.
- **Les tests de table (`t.Run`)** — un seul `Test*` peut exercer des dizaines de cas. L'analyse AST doit descendre dans les `t.Run` pour compter les assertions.
- **Les helpers de test** (`testutil.go`, `fixtures.go`) — des fichiers `is_test=1` peuvent contenir des helpers qui ne sont pas des tests. Filtrer sur `name LIKE 'Test%'` uniquement pour le BFS.
- **`go test -coverprofile` vs statique** — si l'utilisateur a un profil de coverage existant, le parser et l'importer est une feature S2 très utile (vrais résultats d'exécution > statique). Ne pas l'implémenter au MVP mais ne pas rendre l'architecture incompatible.
- **Logs sur stderr uniquement** dans `sentinel-mcp` — stdout est le wire MCP.

---

## 10. Commandes utiles

```bash
# Prérequis : repo indexé par archaeo, blast metrics + tests tournés
archaeo index --repo /path/to/repo
blast metrics --repo /path/to/repo
blast tests --repo /path/to/repo

# Sentinel
sentinel scan --repo /path/to/repo        # analyse et écrit sentinel_*
sentinel report --repo /path/to/repo      # affiche le rapport
sentinel findings --repo /path/to/repo --severity critical

# MCP
sentinel-mcp --repo /path/to/repo
```

Claude Desktop config :
```json
{
  "mcpServers": {
    "sentinel": {
      "command": "/abs/path/bin/sentinel-mcp",
      "args": ["--repo", "/abs/path/to/repo"]
    }
  }
}
```

---

## 11. Comment reprendre

1. Lis ce fichier en entier.
2. Vérifie que Git Archaeologist est indexé et que Blast Radius a tourné (`blast metrics` + `blast tests`).
3. Commence par `internal/store` — c'est le fondement.
4. Lance `make test` après chaque package terminé.
5. Mets à jour ce fichier si tu prends une décision archi ou découvres un piège.
