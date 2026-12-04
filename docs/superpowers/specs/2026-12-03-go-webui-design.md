# lens-dump in Go, with a web UI — Design

**Date:** 2026-12-03
**Status:** draft, awaiting approval (builder check done 2026-12-03)
**Supersedes:** the UI and packaging parts of `2026-11-27-lens-dump-design.md`. Its intent, non-goals and
anti-goals still hold: read-only, never present a partial inventory as complete, never infer a dependency
from the schema instead of the record, never drop a dangling reference, never make the user guess the marks.

## Intent

lens-dump today is a Python TUI. The user wants it as **one binary they can also run on Windows**, and with
the terminal UI replaced by a **web UI** in the browser. What it shows and how it decides stays the same:
one tenant's records, and for a selected record what it needs and what needs it.

Assumed users (stated to the user, not contradicted): the user and perhaps a few technical colleagues who
can put a `config.toml` next to the exe. Not end users who need guided credential entry.

## Approaches

| | Approach | Trade-off | Verdict |
|---|---|---|---|
| A | Keep Python, stdlib `http.server`, package with PyInstaller | Keeps all tested code; but a Windows exe must be built **on Windows**, and there is no Windows machine or CI in this setup | not picked |
| B | **Rewrite in Go**: `net/http`, page embedded with `embed` | Cross-compiles Windows/Linux/macOS from this Linux box, one ~8 MB file; costs a full port of api/model/UI logic and the 212 tests, and risks regressing this week's fixes | **picked by the user** |
| C | Python zipapp (`.pyz`) | Needs Python installed on the Windows machine: not a binary | rejected |

B was picked because A cannot produce a Windows exe here. The regression risk is handled by porting the
tests first (see *Parity*).

## Goals

- One self-contained executable per platform: `windows/amd64`, `linux/amd64`, `darwin/arm64`, built from
  this machine by one script. Go 1.27 is at `~/.local/go/bin` (not on `PATH`).
- Double-click start on Windows works: reads `config.toml` beside the exe, fetches with progress printed in
  the console window, opens the default browser on the page, serves until the window is closed or Ctrl+C.
- The page shows everything the TUI shows (see *The page*).
- Behaviour parity with the Python version, proven by the ported tests and a live comparison.

## Non-goals

- Credential entry in the page; multi-tenant; any write path; migration (still deferred).
- A refresh button: restart the exe to re-fetch.
- Search by family/model name (the filter matches record names only, as today).
- Fetching a user group's own `policies`.
- Code signing. An unsigned exe may trigger SmartScreen ("More info → Run anyway"); documented, not solved.

## Anti-goals (new)

- **The inventory reachable by anyone but the person who started it.** The server binds `127.0.0.1` only,
  on a random free port, behind a per-run random token in the URL path, and rejects any request whose
  `Host` header is not `127.0.0.1:<port>` or `localhost:<port>` (DNS-rebinding guard).
- **The page loading anything from the network.** HTML, CSS and JS are embedded; no CDN, no fonts, no
  analytics. The inventory never leaves the machine except to the Lens API it came from.
- **A double-clicked exe that fails and vanishes.** On Windows, a startup error is printed and the console
  waits for Enter before exiting.
- **The browser holding the decisions.** Graph walks, the "may be incomplete" rule, marks, detail rows and
  grouping are computed in Go, tested in Go, and sent to the page ready to draw. The JS draws and handles
  clicks, expand/collapse and the name filter, nothing else.

## Constraints

- Read-only, enforced in the one transport function: the document must start with `query` (after dropping
  `#` comment lines) and must not contain `mutation` / `subscription` anywhere. Unchanged from Python.
- Dependencies: Go standard library, one TOML parser (`github.com/BurntSushi/toml`), and
  `golang.org/x/sys` (Windows registry, see *Proxy*). Nothing else.
- **Proxy** (user does not know whether the Windows machine uses one): `HTTPS_PROXY`/`HTTP_PROXY` first
  (Go's `ProxyFromEnvironment`); if unset, on Windows only, the proxy from Windows settings
  (`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`: `ProxyEnable`=1 and
  `ProxyServer`, honouring `ProxyOverride` for bypass), which is what Python's `urllib` read. PAC /
  auto-config scripts are not supported; a connection failure in token exchange names the proxy in use, or
  says none was found, so a PAC-only network is diagnosable.
- Snapshot JSON format **identical** to the Python version: same top-level keys in the same order
  (`tenant, sites, rooms, tags, devices, policies, device_groups, users, user_groups, complete`), 2-space
  indent, Python's default escaping (`ensure_ascii`: non-ASCII as `\uXXXX`), no trailing newline, and
  **each record's fields in the order the API returned them**. Go maps sort keys, so records
  must be held in an order-preserving form (e.g. an ordered key/value list decoded from the raw JSON), not
  `map[string]any`. This matters beyond the file: the detail pane lists fields in that order.
- `config.toml`: same three required keys, whitespace-stripped, unknown keys ignored, malformed TOML and
  missing keys are errors naming the key, the secret never appears in an error. On Linux/macOS the
  "group/other can read it" refusal stays (`chmod 600`). **On Windows the check is skipped** (no mode
  bits); the README says to keep the file in your own user folder.
- Default config location: beside the executable (`os.Executable()`), not the working directory, so a
  double-click finds it.

## Parity: what must carry over

The Python suite (`tests/test_api.py`, `test_model.py`, `test_app.py`, `test_config.py`, `test_main.py`) is
the executable spec. **Every test that checks behaviour is ported to Go `testing`**, using the same fixture
(`tests/fixture_snapshot.json`, moved to `testdata/`). Textual-pilot tests (cursor keys, widget layout) are
replaced by HTTP handler tests against the JSON the page draws from. The rules most at risk, each with tests
today, are:

- Region read from `tenant.region.id` and passed to every `deviceSearch` page; missing region aborts.
- Device-count check (`tenant.deviceCount` vs `totalCount`), `--allow-count-mismatch` marks devices `?`.
- `deviceSearch.error` non-null fails the page.
- Pagination guards: `hasNextPage` without a cursor is an error; cursors must be string or integer;
  a repeated cursor (including A/B/A cycles) is an error; `0` and `"0"` are distinct; `Tenant.sites`
  starts at cursor `"0"`.
- Policies fetched once per `POLICY_SCOPES` value, joined, deduplicated by `policyId` (null ids never merged).
- Device groups from root `groups(tenantId:)`, users from `tenant.users` with the `$tid: ID!` / `$tids:
  String!` pair, user groups from `userGroupsForTenant`.
- Completeness: policies and user groups always `?`; users `?` unless count equals `memberCount`.
- Edges: the id table plus the name-matched edges (`DEVICE_MODEL`: `deviceModel`↔`hardwareModel`;
  `FAMILY_MODEL`: `policyFamilyId`↔`model.hardwareFamily.policyFamilyId`; exact, scope-gated).
- Record keys `Type:id`, `ID_FIELD` (`policyId`, `user_id`), synthetic ids (`<no id>`, `#2`), dangling
  references kept in `deps` only.
- Walk: BFS shortest hop, route labels (field when touching the selection, else `via <type>`), the
  back-edge rule, the sort order.
- Error messages stage-named (`token exchange failed: `, `fetch failed: `), redacted (client id, secret,
  bearer token), capped.

**Live comparison before the Python code is deleted** (run by the builder, with the repo's `config.toml`, as
every live check this week was): run both against the real tenant with
`--save-snapshot`; the two snapshot files must be byte-identical apart from list order the API itself
varies (if it varies, compare as sorted), and the graphs built from them must have identical edge sets.

## The page

Same layout and content as the TUI:

```
Tenant: Acme Corp (…) — 29 devices · 6 sites · 11 rooms · 6 tags · 19? policies · 2 device groups · 2? users · 1? user groups
┌ [filter by name…] ─────────┐┌ Device  StudioX52-Lobby ──────────────────────┐
│ ▾ Sites (6)                ││ id                 …                        │
│ ▾ Devices (29)             ││ hardwareFamily     Studio X Family Large    │
│   ▾ Studio X Family Large  ││ model.hardwareFamily.policyFamilyId  …      │
│     ▾ Studio X52 (1)       ││ site               Site-1 (…)                │
│       ● StudioX52-Lobby       │├─────────────────────────────────────────────┤
│ ▾ Policies (19?)           ││ ▲ needs (2)                                 │
│   ▼ Android Video Platf…   ││ ▲ Site  Site-1                 site          │
│ ▾ Device groups (2)        ││ ▼ used by (3) — may be incomplete           │
│ ▾ Users (2?)               ││ ▼ Policy Android Video Platf… policyFamilyId│
│ ▾ User groups (1?)         ││ … 2 more (expand)                           │
└────────────────────────────┘└─────────────────────────────────────────────┘
● selection  ▲ selection needs this  ▼ this needs selection  ▽ indirectly
```

- Left: the inventory tree, types in the current order, Devices nested family → model → device, every
  record row carrying its mark (`●▲▼▽`, glyph **and** colour), `[id synthesised]` where applicable.
  Group headers carry counts and `?`.
- Right top: detail rows. Right bottom: the two cascades with headers; "used by" shows hop 1 with a
  "… N more" toggle, "needs" always in full. **The route label is its own column**, so a long name cannot
  wrap into something that looks like a separate entry.
- Filter box (`/` focuses it, Esc clears): case-insensitive substring on record names; empty families,
  models and types disappear; a selection that is filtered out is cleared.
- Clicking a record in the tree or in a cascade selects it. Arrow-key navigation is not required.
  *(Builder's call.)* Clicking a cascade entry whose record the filter hides clears the filter, so the
  selection is not cleared the instant it is made.

## Shape of the program (decided)

- One Go module at the repo root, a single `main` package in a few flat files (config, api, model, view
  logic, server, main) plus `web/index.html` embedded. No internal package tree.
- Flags unchanged: `--config`, `--snapshot`, `--save-snapshot`, `--allow-count-mismatch`; plus
  `--no-browser` (print the URL only), useful for tests and remote shells. The URL is always printed.
- HTTP surface, all under `/<token>/`: the page; one JSON endpoint for the static view (tenant line, tree
  with marks-free rows, incomplete types); one JSON endpoint per selected record key (detail rows, both
  cascades with headers and per-entry hop/glyph/route, and the record-key → mark map for the tree).
  Unknown token → 404, bad `Host` → 403, unknown record key → 404.
- Opening the browser: `rundll32 url.dll,FileProtocolHandler` on Windows, `open` on macOS, `xdg-open` on
  Linux; failure is not an error (the URL is printed).
- `build.sh`: `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"` for the three targets into `dist/`
  (gitignored). Binaries are named `lens-dump-<os>-<arch>[.exe]`.
- **No commits** (user's decision). The Python code is the parity reference and is **not deleted** by
  this work: it stops after the Go version passes its tests and the live comparison, and deleting Python,
  `requirements.txt` and `.venv` is left to the user. The README gains the binary's instructions (build,
  config beside the exe, proxy, SmartScreen note, first-run notes carried over); the Python sections are
  marked as the old version until the user removes it.

## Left to the builder

- Exact JSON shapes of the two endpoints, file split within `main`, CSS and JS structure.
- How to detect "started by double-click" for the wait-on-error (always waiting on Windows is acceptable).
- How the ordered record representation is implemented, as long as snapshot bytes and detail-row order
  match Python.

## Risks

- **The Windows exe cannot be run here.** Windows-only paths (permission skip, browser launch, wait on
  error) are small and isolated; the user runs the first Windows smoke test.
- The JS has no automated browser test in this environment; it is kept thin so the Go tests cover the
  decisions. A headless HTTP test checks the page is served and references only embedded assets.
