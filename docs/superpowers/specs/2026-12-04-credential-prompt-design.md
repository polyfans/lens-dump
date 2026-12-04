# Credentials typed at start, Python removed — Design (short)

**Date:** 2026-12-04
**Status:** approved in conversation 2026-12-04
**Builds on:** `2026-12-03-go-webui-design.md`, `2026-12-04-migration-ticks-design.md`.

## Intent

No credentials file. A live run asks for the three values in the console every time and keeps them in memory only.
The Python reference implementation and everything that only served it are deleted, so the repo holds just the Go
tool.

## Behaviour (agreed)

- Live run (no snapshot file given): the console asks, in this order, `Tenant ID: `, `Client ID: `,
  `Client secret: `. The secret is typed without echo. Each value is whitespace-trimmed; an empty value asks again
  (*builder's call*). The values live in the `Config` value in memory only: never written to disk, never sent to
  the page, never in an export, never echoed in an error (redaction as today).
- A snapshot file given (`--snapshot`, or a file dropped on the exe): no prompt.
- A wrong value fails the token exchange with today's stage-named error; the program exits (on Windows it waits
  for Enter first, as today).
- Stdin that is not a terminal (piped): the three lines are read in order without echo control (*builder's call*,
  so scripts and tests can feed them). End of input before all three → error `"lens-dump: no <field> given"`.
- Hidden input uses `golang.org/x/term` (`term.IsTerminal`, `term.ReadPassword`); it builds on `golang.org/x/sys`,
  already a dependency.

## Removed

- `--config`, `LoadConfig`, `config.go`/`config_test.go`, the mode check, `github.com/BurntSushi/toml`.
- Files: `config.toml` (the user asked; it held the real credentials), `config.example.toml`, `api.py`, `app.py`,
  `config.py`, `main.py`, `model.py`, `requirements.txt`, `tests/` (Python tests; the fixture moves to
  `testdata/fixture_snapshot.json`), `.venv/`, `__pycache__/`.
- Go tests that compared against Python at run time (`TestFixtureRoundTripsByteIdentical`,
  `TestEveryQueryIsVerbatimFromPython`): they would only ever skip now. Their checks stay covered by
  `TestFixtureSnapshotBytesAreGolden` and `TestQueriesSelectWhatTheServerNeeds`.
- README: the Python section, `config.toml` setup and the permission notes; `.gitignore`: Python/venv entries
  (`config.toml` stays ignored so an old copy can never be committed by accident).
- Kept: the dated design and plan documents in `docs/superpowers/` (history), the Python `Config` *type* name in
  Go (`Config{ClientID, ClientSecret, TenantID}` is still what the client uses).

## Anti-goals

- A secret on screen, in a file, in shell history or in a process list (so no `--client-secret` flag).
- A prompt when no credentials are needed.

## Approaches

| | Approach | Verdict |
|---|---|---|
| A | Console prompt, secret hidden with `x/term` | **picked** |
| B | Enter the values on the web page | rejected: the base spec's non-goal; the page would hold a secret and need a write path before fetching |
| C | Environment variables | rejected: the user wants to type them each time; values would linger in the environment |
