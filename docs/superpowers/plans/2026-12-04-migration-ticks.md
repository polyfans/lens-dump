# Migration ticks, export and drag-drop open — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Tick records for a later migration (implied ticks greyed out), keep the ticks in a file, export data plus ticks as one snapshot file, and open such a file by dropping it on the exe.

**Architecture:** A new `migration.go` holds the closure rule, the ticks document and its storage (`Ticks`); `snapshot.go` gains an optional `migration` section; `server.go` gains three endpoints; the page draws checkboxes from server state; `main.go` picks the ticks file. All decisions stay in Go.

**Tech Stack:** Go 1.27 (`GO=~/.local/go/bin/go`), stdlib only beyond the existing deps.

**Spec:** `docs/superpowers/specs/2026-12-04-migration-ticks-design.md` (builds on `2026-12-03-go-webui-design.md`).

## Global Constraints

- **No commits** (user's decision); every task ends with a green `$GO test ./...`. Python files stay untouched.
- Nothing new is ever sent to Lens: the only new writes are local files.
- A snapshot with nothing ticked stays byte-identical to the Python version's (`TestFixtureSnapshotBytesAreGolden` keeps passing).
- Every save: temp file in the target's folder, mode 0600, rename over the target.
- Page: data only through `textContent`/`createElement`; nothing loaded from the network.
- Ticks file: `--migration FILE` if given; else the opened snapshot file; else `migration.json` beside the exe.

## Review Focus

1. **Ticks file of another tenant:** not loaded, not overwritten, page says so and checkboxes are disabled. Test: Task 2 `TestATicksFileOfAnotherTenantIsNeitherLoadedNorOverwritten`.
2. **A save that fails half-way or cannot write** (file opened from a read-only mail-attachment folder): the original file is intact, the error reaches the page, the tick stays in memory. Test: Task 2 `TestAFailedSaveKeepsTheFileAndTheTick`.
3. **A foreign web page posting a tick** (cross-site request to localhost): refused. Test: Task 3 `TestTickRefusesCrossSiteRequests`.
4. **Tenant names with `/`, `"`, `..`, non-ASCII or empty** in the export filename: a safe, non-empty `Content-Disposition`. Test: Task 3 `TestExportFilenameIsSafe`.
5. **A hand-edited ticks file with a key for a record that no longer exists:** kept, listed as missing, never dropped on the next save. Test: Task 1 `TestMissingKeysStayAndAreMarked` and Task 2 `TestSavingKeepsSelectedKeysNotInTheData`.

---

### Task 1: The closure rule

**Files:** Create `migration.go`; Test `migration_test.go`

**Interfaces:**
- Consumes: `Graph`, `Record`, `Edge`, `Key` (model.go).
- Produces:
  - `type Included struct { Key, Type, ID, Name, Why string; Missing, Implied bool }` — `Implied` is true when any step from another record reaches it, even if it is also selected (its box is then disabled)
  - `func (g *Graph) MigrationSet(selected []string) []Included` — breadth-first from `selected` in the given order. Steps from a non-Policy record: each `Deps` edge (why `"needed by <name>"`), then each `Rdeps` edge whose source is a Policy (why `"applies to <name>"`), where `<name>` is the record stepped from. A Policy has no steps. Explicit ticks get why `"selected"`. First reach wins. A key with no record: `Missing: true`, `Type`/`ID` split at the first `:`, `Name` = key, no steps from it. Output order: selected first (given order), then reach order.
  - `func (g *Graph) MigrationMayBeIncomplete(set []Included) bool` — true when `g.IncompleteTypes()["Policy"]` and the set holds a non-missing Device, Site or DeviceGroup.

- [ ] **Step 1: Write the failing tests** (fixture graph; `whys := map[key]why`):

```go
func TestADeviceBringsWhatItNeedsAndThePoliciesOnIt(t *testing.T)
// MigrationSet(["Device:dev-1"]) keys == {Device:dev-1 "selected", Site:site-a "needed by Device-42", Room:room-1 "needed by Device-42",
//   Tag:tag-mtr, Tag:tag-fin, DeviceGroup:group-1, User:user-1 (all "needed by Device-42"), UserGroup:ugrp-1 "needed by Ada",
//   Policy:pol-1 "applies to Device-42", Policy:pol-site "applies to Berlin HQ", Policy:pol-group "applies to Meeting rooms"}
func TestAPolicyComesAlone(t *testing.T)            // MigrationSet(["Policy:pol-1"]) == [{Policy:pol-1 … "selected"}]
func TestASiteDoesNotBringWhatUsesIt(t *testing.T)  // MigrationSet(["Site:site-a"]) keys == {Site:site-a, Tag:tag-mtr, Policy:pol-site}
func TestAFamilyPolicyDoesNotFanOut(t *testing.T)   // policyGraph with FAMILY_MODEL "BT Adapter Group" pf + dev-2 of that family:
// MigrationSet(["Device:dev-1"]) contains Policy:pf "applies to Device-42" and NOT Device:dev-2
func TestMissingKeysStayAndAreMarked(t *testing.T)  // MigrationSet(["Device:gone", "Device:dev-dangling"]): Device:gone {Type Device, ID gone, Missing, "selected"};
// Site:site-missing {Missing, "needed by dev-dangling"}
func TestSelectedFirstThenReachOrderAndNoDuplicates(t *testing.T) // MigrationSet(["Tag:tag-mtr","Device:dev-1"]): [0]=tag-mtr "selected" Implied=true, [1]=dev-1 "selected" Implied=false, no key twice
func TestMayBeIncomplete(t *testing.T)              // true for dev-1's set; false for MigrationSet(["Tag:tag-mtr"]) and for ["Policy:pol-1"];
// false for dev-1's set when every complete flag is true
```

- [ ] **Step 2: Run** `$GO test -run 'Migration|Policy|Site|Missing|Selected|MayBe' ./...` — Expected: FAIL (undefined: MigrationSet).
- [ ] **Step 3: Implement** in `migration.go`.
- [ ] **Step 4: Run** `$GO test ./...` — Expected: PASS.

---

### Task 2: Ticks document, snapshot section, storage

**Files:** Modify `snapshot.go`, `migration.go`; Test `migration_test.go`, `snapshot_test.go`

**Interfaces:**
- Consumes: Task 1; `LoadSnapshot`, `Snapshot.JSON`, `EncodePython`, `Decode`.
- Produces:
  - `Snapshot` gains `Migration Obj` (nil = no section). `LoadSnapshot` accepts an optional top-level `migration` (must be an object, else `not a lens-dump snapshot: 'migration' is not an object`); `JSON()` appends it after `complete` only when non-nil.
  - `func ParseTicks(v any) (tenantID string, selected []string, err error)` — `v` must be an object with `tenant.id` a string and `selected` a list of strings; else error `"not a lens-dump ticks file: <what>"`.
  - `func (g *Graph) TicksDocument(selected []string) Obj` — keys in order `tenant` (`{id, name}` from `g.Tenant`), `selected`, `included` (objects `key,type,id,name,why,missing,implied`), `mayBeIncomplete`.
  - `func writeAtomic(path string, data []byte) error` — temp in `filepath.Dir(path)`, `Chmod 0600`, write, close, `os.Rename`; temp removed on any failure. `main.go`'s `writePrivate` is replaced by it.
  - `type Ticks struct` (mutex inside) with `func OpenTicks(g *Graph, snap *Snapshot, path string, inSnapshot bool) (*Ticks, error)`:
    - `inSnapshot`: read ticks from `snap.Migration`, save writes `snap` (with `Migration` set to the document, or nil when nothing is ticked) to `path`.
    - else: read `path` if it exists (missing = no ticks; unreadable/invalid = error), save writes `TicksDocument` alone (EncodePython).
    - tenant id ≠ `g.Tenant` id → no error, `Blocked = "<path> belongs to tenant <id>, not <id>; ticks are not saved (use --migration to pick another file)"`, nothing loaded.
  - `func (t *Ticks) Set(key string, on bool) error` — refuses when blocked or key unknown and not already selected; updates the in-memory selection first, then saves; a save error is returned and kept as `SaveError` in the state, the selection is kept.
  - `type TickState struct { Selected []string; Included []Included; MayBeIncomplete bool; Path, Blocked, SaveError string }` and `func (t *Ticks) State() TickState`.
  - `func (t *Ticks) Export() []byte` — `snap` with the current document (nil when nothing ticked), `JSON()` bytes.

- [ ] **Step 1: Write the failing tests**

```go
func TestASnapshotRoundTripsItsMigrationSection(t *testing.T) // fixture + Migration Obj → JSON → LoadSnapshot → same Migration; section is last key
func TestASnapshotWithoutTicksStaysByteIdentical(t *testing.T) // Export() with nothing ticked == fixture bytes minus final "\n"
func TestParseTicksRejectsWrongShapes(t *testing.T) // `[]`, `{}`, `{"tenant":{"id":1},"selected":[]}`, `{"tenant":{"id":"t"},"selected":[1]}` → error with "not a lens-dump ticks file"
func TestTicksSaveToMigrationJSONAndLoadBack(t *testing.T) // OpenTicks(path absent) → Set("Device:dev-1",true) → file mode 0600, ParseTicks gives ["Device:dev-1"];
// a new OpenTicks on that path has State().Selected == ["Device:dev-1"] and Included[0].Why "selected"
func TestTicksSaveIntoTheOpenedSnapshot(t *testing.T) // inSnapshot: Set → file LoadSnapshot's Migration.selected == ["Device:dev-1"]; Set(false) → file == fixture bytes again
func TestAnImpliedTickCannotBeUnticked(t *testing.T) // Set("Device:dev-1",true); Set("Site:site-a",false) → no change to Included (site-a still there)
func TestATicksFileOfAnotherTenantIsNeitherLoadedNorOverwritten(t *testing.T) // file with tenant.id "other": State().Blocked names "other" and "tenant-1",
// Selected empty, Set returns error, file bytes unchanged
func TestAnInvalidTicksFileIsAnErrorAndUntouched(t *testing.T) // "not json" → OpenTicks error; bytes unchanged
func TestAFailedSaveKeepsTheFileAndTheTick(t *testing.T) // dir chmod 0500 (skip on windows/root): Set returns error, State().SaveError non-empty,
// State().Selected == ["Device:dev-1"], original file bytes unchanged, no temp files left in dir
func TestSavingKeepsSelectedKeysNotInTheData(t *testing.T) // file selects "Device:gone": after Set("Tag:tag-fin",true) the saved selected == ["Device:gone","Tag:tag-fin"]
```

- [ ] **Step 2: Run** `$GO test ./...` — Expected: FAIL (undefined: OpenTicks …).
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `$GO test ./...` — Expected: PASS (including the existing golden and Python round-trip tests).

---

### Task 3: Endpoints

**Files:** Modify `server.go`; Test `server_test.go`

**Interfaces:**
- Consumes: `Ticks`, `TickState`, `Included` (Task 2).
- Produces: `func NewHandler(g *Graph, ticks *Ticks, token string, port int) http.Handler` (callers updated). New routes under `/<token>/`:
  - `GET api/migration` → `{"selected":[…], "included":[{key,type,id,name,why,missing,implied}], "mayBeIncomplete":bool, "path":…, "blocked":…, "saveError":…}`.
  - `POST api/tick` body `{"key":string,"ticked":bool}` → same JSON as `api/migration`; 200 even when the save failed (the error is in `saveError`); 409 with the state when `Set` refuses (blocked, unknown key). Refused with 403 unless `Content-Type` is `application/json` (parameters allowed), and when an `Origin` header is present and not `http://<r.Host>`. Other methods on it → 405.
  - `GET api/export` → `Export()` bytes, `Content-Type: application/json`, `Content-Disposition: attachment; filename="<name>"` with `name = safeName(tenant name) + "-" + YYYY-MM-DD + ".snapshot.json"`; `safeName` maps every char outside `[A-Za-z0-9._-]` to `-`, trims leading `.`/`-`, falls back to `"lens-dump"` when empty.
  - `api/record` gains `"migration": "<why>"` (`""` when the record is not in the set).

- [ ] **Step 1: Write the failing tests**

```go
func TestTickEndpointTicksAndReportsTheSet(t *testing.T) // POST {"key":"Device:dev-1","ticked":true} → 200, included has Site:site-a "needed by Device-42"; GET api/migration agrees
func TestTickRefusesCrossSiteRequests(t *testing.T) // Content-Type text/plain → 403; Origin "https://evil.example" → 403; Origin "http://127.0.0.1:4321" → 200; GET api/tick → 405; nothing ticked by the refused ones
func TestTickOnABlockedFileIs409(t *testing.T)
func TestExportCarriesTheTicks(t *testing.T) // after a tick, api/export body LoadSnapshot's Migration selected == ["Device:dev-1"]; Content-Disposition starts `attachment; filename="Fixture-Tenant-`
func TestExportFilenameIsSafe(t *testing.T) // safeName for "a/b\"c", "../x", "Büro", "" → "a-b-c", "x", "B-ro", "lens-dump"
func TestRecordShowsItsMigrationStatus(t *testing.T) // after ticking dev-1: record Site:site-a "migration" == "needed by Device-42"; Room:room-unrelated == ""
```

- [ ] **Step 2: Run** `$GO test ./...` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `$GO test ./...` — Expected: PASS.

---

### Task 4: The page

**Files:** Modify `web/index.html`; Test `server_test.go` (static checks)

**Interfaces:** Consumes Task 3's endpoints.

- Each tree row gets a checkbox before the mark: checked when the key is in `included`; disabled when its entry has `implied` true, or when `blocked`. Clicking it posts `api/tick` and redraws all boxes from the reply; clicking the box never selects the row.
- Above the tree: `Migration: <n> ticked · <m> records` + `— may be incomplete` when `mayBeIncomplete`, an **Export** link (`href="api/export"`, `download`), and a line for `blocked` or `saveError` when non-empty.
- Detail pane: under the title, `In migration: <why>` when non-empty.
- Static test `TestPageHasCheckboxesAndExport` — index.html contains `type = "checkbox"`, `"api/tick"`, `"api/export"`.
- [ ] **Step 1:** write `TestPageHasCheckboxesAndExport`; run — FAIL.
- [ ] **Step 2:** implement; `$GO test ./...` — PASS.
- [ ] **Step 3:** headless Chromium check (scratchpad `cdp.py`) on the fixture: tick Device-42 → Berlin HQ checked+disabled, pol-site checked+disabled; untick Device-42 → both clear; Export downloads a file that `--snapshot` opens with Device-42 ticked. No console errors.

---

### Task 5: main, README

**Files:** Modify `main.go`, `README.md`; Test `main_test.go`

**Interfaces:**
- `run` gains `--migration` (help contains `ticks file`); one positional argument = `--snapshot`; positional plus `--snapshot`, or more than one positional → exit 2 `"lens-dump: …"`.
- Ticks file: `--migration` → `OpenTicks(g, snap, it, false)`; else `--snapshot` given → `OpenTicks(g, snap, snapshotPath, true)`; else `OpenTicks(g, snap, beside-exe migration.json, false)` (`defaultMigrationPath(exe, err)` like `defaultConfigPath`). An `OpenTicks` error → exit 1. A `Blocked` state is printed as one stdout line and serving continues.
- `var serve = func(g *Graph, ticks *Ticks, noBrowser bool, stdout io.Writer) error`, `serveOn(l, g, ticks, noBrowser, stdout)`.

- [ ] **Step 1: Write the failing tests**

```go
func TestADroppedFileOpensAsASnapshot(t *testing.T)      // run([fixture]) serves; run([fixture, "--snapshot", fixture]) and run([a, b]) → 2
func TestTicksGoIntoTheOpenedSnapshotByDefault(t *testing.T) // copy fixture to tmp, run --snapshot copy; serve recorder gets ticks with State().Path == copy
func TestMigrationFlagWins(t *testing.T)                 // --snapshot copy --migration tmp/m.json → Path == m.json
func TestLiveRunTicksGoBesideTheExe(t *testing.T)        // defaultMigrationPath(filepath.Join("C:","tools","lens-dump.exe"), nil) == filepath.Join("C:","tools","migration.json")
func TestAnInvalidTicksFileStopsTheStart(t *testing.T)   // --migration file "junk" → 1, stderr "lens-dump: … not a lens-dump ticks file"
```

- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** `$GO test ./... && GOOS=windows $GO vet ./...` — PASS.
- [ ] **Step 5: README** — section "Marking records for a migration": the rule (needs + policies that apply; a policy alone; nothing that merely uses a record), the three ticks-file locations, Export and drag-drop, the tenant guard, `--migration` in the flags table; note that an exported file holds the whole inventory.
- [ ] **Step 6:** `./build.sh`; `dist/lens-dump-linux-amd64 --help` shows `--migration`.

---

### Task 6: Final review

- [ ] Whole-change review by a fresh reviewer (plan, spec, this plan's Review Focus); fix pass per executing-plans; rebuild `dist/`.
