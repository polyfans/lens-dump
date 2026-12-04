# Credentials typed at start, Python removed — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ask for tenant id, client id and client secret in the console on every live run (secret hidden, memory only), and delete the config file and the Python legacy.

**Architecture:** `config.go` is replaced by `prompt.go` with one function that reads the three values from a reader, hiding the secret when stdin is a terminal. `main.go` calls it only when no snapshot file is given. Then the Python files go, the fixture moves to `testdata/`.

**Tech Stack:** Go 1.27 (`GO=~/.local/go/bin/go`), `golang.org/x/term` (new), `golang.org/x/sys`; `github.com/BurntSushi/toml` removed.

**Spec:** `docs/superpowers/specs/2026-12-04-credential-prompt-design.md`

## Global Constraints

- No commits (user's decision). Runs only after the migration-ticks review fix pass is complete.
- Credentials: memory only; never in a file, the page, an export or an error.
- Execution choice: native (the user chose native for the previous plan of the same session; this plan is its continuation).

## Review Focus

1. **A pasted value with a trailing newline or spaces** (copied from a password manager): trimmed, accepted. Test: Task 1 `TestPromptTrimsAndAsksAgainForEmpty`.
2. **The secret echoed** on a terminal, or printed back in a prompt or error: never. Test: Task 1 `TestPromptNeverPrintsTheSecret`.
3. **Ctrl+D / closed stdin mid-prompt**: a clean one-line error, not a hang or panic. Test: Task 1 `TestPromptStopsCleanlyAtEndOfInput`.
4. **A snapshot run prompting anyway** (drag-and-drop recipient has no credentials): never. Test: Task 1 `TestASnapshotRunNeverPrompts`.
5. **Tests that silently skip after Python is gone**: none left that depend on `.venv`. Check: Task 2 step 3 `grep -n venv *_test.go` is empty.

---

### Task 1: Prompt instead of config file

**Files:** Create `prompt.go`, `prompt_test.go`; Modify `main.go`, `main_test.go`, `go.mod`; Delete `config.go`, `config_test.go`.

**Interfaces:**
- Produces: `func askCredentials(in io.Reader, out io.Writer, readSecret func() (string, error)) (Config, error)` — prompts `Tenant ID: `, `Client ID: `, `Client secret: ` on `out`; reads lines from one `bufio.Reader` over `in`; the secret comes from `readSecret` when it is non-nil (then a newline is written to `out` after it), else from the next line; values trimmed; an empty value prints `"(required)\n"` and asks again; end of input → error `"no <tenant ID|client ID|client secret> given"`.
- `main.go`: `var stdin io.Reader = os.Stdin`; `var readSecret = func() func() (string, error)` returning `term.ReadPassword(int(os.Stdin.Fd()))` as a string when `term.IsTerminal(int(os.Stdin.Fd()))`, else nil. A live run calls `askCredentials(stdin, stdout, readSecret())`; a snapshot run never does. `--config` flag removed; `Config` type moves to `prompt.go`.

- [ ] **Step 1: Write the failing tests**

```go
func TestPromptReadsTheThreeValuesInOrder(t *testing.T) // in "t1\nc1\ns1\n", readSecret nil → Config{"c1","s1","t1"}; out == "Tenant ID: Client ID: Client secret: "
func TestPromptTrimsAndAsksAgainForEmpty(t *testing.T) // in "  t1 \n\n c1\r\n s1 \n" → Config{"c1","s1","t1"}; out contains "(required)" once
func TestPromptUsesTheHiddenReaderForTheSecret(t *testing.T) // in "t1\nc1\n", readSecret returns " s1\n" → ClientSecret "s1"; in had no third line
func TestPromptNeverPrintsTheSecret(t *testing.T) // both modes: out does not contain "s1"
func TestPromptStopsCleanlyAtEndOfInput(t *testing.T) // in "t1\n" → error "no client ID given"; in "" → "no tenant ID given"
func TestASnapshotRunNeverPrompts(t *testing.T) // stdin = reader that fails the test on Read; run([fixture]) → 0
func TestALiveRunPromptsThenFetches(t *testing.T) // stdin "t1\nc1\ns1\n", fakeLens server via a test hook for the client URLs; serve recorder called; stdout starts "Tenant ID: "
```

- [ ] **Step 2: Run** `$GO test ./...` — Expected: FAIL (undefined: askCredentials).
- [ ] **Step 3: Implement**; `$GO get golang.org/x/term`; delete `config.go`, `config_test.go`; `$GO mod tidy` (BurntSushi gone from go.mod).
- [ ] **Step 4: Run** `$GO test ./... && GOOS=windows $GO vet ./... && GOOS=darwin $GO vet ./...` — Expected: PASS.

### Task 2: Remove the Python legacy and the config file

- [ ] **Step 1:** `mkdir testdata && mv tests/fixture_snapshot.json testdata/`; `fixturePath = "testdata/fixture_snapshot.json"`; delete `TestFixtureRoundTripsByteIdentical`, `TestEveryQueryIsVerbatimFromPython` and the `python()` helper.
- [ ] **Step 2:** delete `config.toml`, `config.example.toml`, `api.py`, `app.py`, `config.py`, `main.py`, `model.py`, `requirements.txt`, `tests/`, `.venv/`, every `__pycache__/`.
- [ ] **Step 3:** `grep -n 'venv\|python' *.go` — Expected: nothing. `$GO test ./...` — Expected: PASS, and the golden/query tests run (not skip).
- [ ] **Step 4:** README: drop the Python section, `config.toml` setup and permission notes; describe the prompt (paste works, secret hidden, nothing stored, snapshot runs need none); flags table without `--config`. `.gitignore`: drop `.venv/` and Python entries, keep `config.toml` and `*.snapshot.json`.
- [ ] **Step 5:** `./build.sh`; `printf 't\nc\ns\n' | dist/lens-dump-linux-amd64 --no-browser` against no network is not run (it would contact Lens); instead `dist/lens-dump-linux-amd64 --help` shows no `--config`.
- [ ] **Step 6:** final review (fresh reviewer), fix pass.
