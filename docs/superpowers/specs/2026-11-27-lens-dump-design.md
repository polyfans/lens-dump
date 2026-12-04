# lens-dump — Design

**Date:** 2026-11-27
**Status:** approved 2026-11-28 (credentials revised to `config.toml` at user request, 2026-11-28)

## Intent

A read-only terminal tool that pulls one Poly Lens tenant's real records and
shows what actually belongs to it — and, when you click a record, which other
records it depends on and which depend on it.

The why: before anything can be moved, copied or reasoned about, the tenant's
real shape has to be visible. The sibling tool (`lens-api-discovery`) answers
"what *could* a device link to, per the schema". This one answers "what *does*
this device link to, in this tenant, right now". Those are different questions,
and only the second one can tell you whether a reference is actually set —
because in this schema **every** reference is nullable.

## Goals

- Authenticate from a `config.toml` (client id, client secret, tenant id) and pull the
  tenant's Sites, Rooms, Tags, Devices and Policies.
- Browse that inventory in a TUI: pick a type, pick a record, see its fields.
- Click a record and **see, in the same list, which other records light up** —
  both the ones it needs and the ones that need it, marked differently.
- Be obviously and structurally incapable of changing anything.

## Non-goals

- **Migration.** Explicitly deferred by the user: *"migration is later. don't
  consider it yet."* No write path, no target tenant, no diffing, no export of
  a migration manifest. The dependency model is the thing migration will later
  need; building it is in scope, using it is not.
- Persisting a selection. Selection is a view state that dies with the process.
- Schema exploration. `lens-api-discovery` already does that and this tool does
  not link to it.
- Editing, provisioning, registering, deleting — anything that writes.
- Multi-tenant. One tenant per run, named in `config.toml`.

## Anti-goals

Things that would make this a failure even if it ran:

- **Presenting a partial inventory as complete.** If a fetch page fails, the
  tool says so loudly and labels the inventory incomplete. It never renders a
  truncated set as though it were the tenant.
- **Any mutation reaching the API.** Not guarded by convention — guarded by a
  check in the single transport function.
- **Inferring a dependency from the schema instead of the record.** `Device.site`
  is nullable; a device with no site has no site dependency. The schema says what
  is possible, the record says what is true, and only the record may drive the
  cascade.
- **A cascade that silently drops a dependency.** If the tool cannot resolve a
  referenced id to a loaded record, it shows the dangling reference rather than
  omitting it.
- Making the user guess which marks mean "needs" and which mean "needed by".

## Constraints

- Read-only, enforced in code.
- Credentials come from a `config.toml` file; they are never logged, never
  echoed, and the file is refused if group- or world-readable.
- Python 3.11+. Standard library for everything except the TUI.
- Terminal-only. No browser, no server.

## Approaches

The consequential choice was **when to fetch**, because it decides whether the
"what depends on this" half of the cascade can be answered at all.

**A. Eager snapshot — chosen.** Page through everything once at startup, build
the graph in memory, then the TUI is pure local logic.
- Both cascade directions are exact, because the full set is present.
- One consistent read; nothing shifts mid-session.
- `Tenant.deviceCount`, `Site.roomCount` and each connection's `total`/
  `totalCount` give a real progress bar and tell the user the cost before it is
  paid.
- Least code: fetch once, then no cache, no invalidation, no half-loaded states.
- Costs a startup wait and holds the inventory in RAM.

**B. Lazy drill-down — rejected.** Fetch on expand. Instant start, least
traffic. Rejected because the "used by" direction becomes a lie: clicking a site
could only list the devices that happened to be loaded, so "contains: 2 devices"
would appear where there are 43. That is the project's first anti-goal.

**C. Hybrid (eager spine, counted device leaves) — rejected for now, kept as
the fallback.** Eager on sites/rooms/tags/policies, counts only for devices,
device pages on demand. Honest, and faster to start. Rejected because the
purpose is a completeness question, and because the policy reverse-index forces
a full policy load anyway, so part of "eager" is not optional. If a real tenant
turns out to hold enough devices that startup is painful, this is the change to
make, and the fetch layer is identical either way.

## How it works

### Credentials

`config.toml` beside the program, read with stdlib `tomllib`:

```toml
client_id = ""
client_secret = ""
tenant_id = ""

# optional
# region = "EU-1"   # omitted from the device query entirely when unset
# token_url = "..."  # has a default
# api_url = "..."    # has a default
```

*My call, revised:* TOML via `tomllib` rather than a `.env` file. The user asked
for a config toml; it needs no parser at all, it matches the sibling project's
convention, and it is strictly less code than the hand-rolled `.env` reader this
design originally specified. The file is refused outright if its mode grants any
group or other bit, checked on the same open handle that is then parsed.

Defaults: token `https://login.lens.poly.com/oauth/token`, api
`https://api.silica-prod01.io.lens.poly.com/graphql`.

Auth is OAuth2 client-credentials; the access token goes in an
`Authorization: Bearer` header. Failures are named by stage ("token exchange
failed", "fetch failed") so a wrong secret is distinguishable from a wrong URL.
Secrets are redacted from every error string before it is shown.

### Read-only enforcement

All HTTP goes through one function. Before sending, it checks the GraphQL
document begins with `query` and contains no `mutation` or `subscription`
keyword, and raises if not. Every document is a module-level constant; none is
built from user input. That is the whole mechanism — one check on the one path,
rather than a policy spread across call sites.

### The fetch

Six queries.

| # | What | Path | Paging |
|---|------|------|--------|
| 1 | Tenant | `tenant(id: $tid)` -> `id name deviceCount memberCount` | — |
| 2 | Sites | `tenant.sites(first: 100, after: $cursor)` -> `SiteConnection` | `pageInfo.hasNextPage` / `endCursor` |
| 3 | Rooms | `tenant.roomData(params: {limit: 100, cursor: $cursor})` -> `RoomConnectionObject` | `pageInfo.hasNextPage` / `endCursor`, `total` |
| 4 | Tags | `tenant.lensTagsPaginated(params: {limit: 100, cursor: $cursor})` -> `TagConnectionObject` | as rooms |
| 5 | Devices | `deviceSearch(params: {pageSize: 100, nextToken: $tok})` -> `DeviceSearchConnection` | `pageInfo.hasNextPage` / **`nextToken`**, `pageInfo.totalCount` |
| 6 | Policies | `getPolicies(tenantId: $tid)` -> `[Policy]` | none offered |

Set every page size explicitly. `Tenant.sites` happens to default to
`first: 100` already, but `roomData`, `lensTagsPaginated` and `deviceSearch` all
default to **10**, and a forgotten page size there fetches a tenth of the tenant
and looks like success.

Notes that cost time if rediscovered later:

- **Use `deviceSearch`, not `searchDevices`.** `searchDevices` is marked
  deprecated in the live schema ("Use deviceSearch instead for a cleaner and
  more consistent interface"). `deviceSearch` returns
  `DeviceSearchConnection {edges: [DeviceSearchNode], pageInfo, error}`, so each
  device needs an extra `edges[].node` unwrap, and its page size argument is
  `pageSize`, not `limit`.
- `DeviceSearchConnection` has an **`error: String` field** — a per-response
  error channel alongside the edges. *My call:* a non-null `error` is a failed
  page and aborts the fetch, even if edges came back, because a partial page
  cannot be distinguished from a complete one.
- `totalCount` lives on `DevicePageInfo`, not on the connection.
- Devices come from `deviceSearch`, not from the tenant — `Tenant` exposes
  `deviceCount` but no device list. Going via `Site.devices` would miss every
  device with no site assigned.
- `deviceSearch` pages on an opaque `nextToken`, not a cursor. It is the one
  connection in this set with its own paging shape.
- `getPolicies` offers no pagination at all, so policy completeness is
  structurally unprovable (see *Completeness* below).
- Sites are reachable two ways (`sites` -> `SiteConnection`, `siteData` ->
  `SiteConnectionObject`). *My call:* use `sites`, because its `first`/`after`
  paging is the plain Relay shape.
- `Policy` names its key `policyId`, not `id`. *My call:* normalise to `id` at
  the model boundary so one lookup table serves every type.

### `region`, and proving we read the right tenant

Both device queries take `region: String = "US-1"`. A wrong region plausibly
returns zero devices or another region's devices **with no error** — anti-goal
one happening silently. Two mitigations, both *my call*:

1. An optional `region` key in `config.toml`. When unset the argument is omitted
   entirely rather than hardcoded, so the server's own default applies.
2. A consistency check at the end of the fetch: `tenant.deviceCount` (which is
   scoped by the tenant id) against `pageInfo.totalCount` from the device query
   (which is scoped by the token and the region). A mismatch aborts with an
   explicit error naming both numbers.

That second check also covers a subtler failure: `deviceSearch` takes no tenant
id, so devices come from the token's scope, while `tenant(id:)`, `roomData` and
`getPolicies` take the id from `config.toml`. If those disagree, the tool would
otherwise render sites from one tenant and devices from another and look
entirely confident about it.

### Completeness

Two different situations, deliberately handled differently:

- **A page fails** (HTTP error, GraphQL `errors`, a non-null `error` field):
  abort the fetch with a stage-named error. Nothing is trustworthy, so the TUI
  never starts.
- **An endpoint cannot prove completeness** — only `getPolicies`, which offers
  no paging. The model carries a per-type `complete: bool`, the header marks
  that type with a `?`, and any cascade result containing such a record is
  labelled possibly-incomplete. This cannot be solved by aborting, because
  there is no failure to detect.

### Query cost

`Query.calculateQueryCost` exists and returns `queryCost`, `costUsed`,
`costRemaining`, `secondsToReset` — so the API meters spend against a resetting
budget. *My call:* no retry or backoff in the first version. Page sizes are
modest, the fetch is one pass, and `--save-snapshot` means the UI is built and
tested without re-spending. If the first real run against a live tenant hits a
limit, the fix is a backoff in the single transport function using
`secondsToReset`, and that is the only place it would land.

Progress is printed as plain lines before the TUI starts ("sites 14/14",
"devices 200/312"), using the counts the API gives.

Two flags, *my call*, because re-pulling a tenant on every run while building
the UI is slow and because it makes the whole tool testable without the network:
`--save-snapshot FILE` writes the raw fetched records as JSON, and
`--snapshot FILE` loads them instead of fetching. A snapshot is raw API data, so
it carries no derived state and cannot drift from the model.

### The dependency model

Edges are read **per record, from live data**. Each is a real typed field or a
real id value, never a schema possibility:

Dependencies — "this record needs that one" (▲):

| From | To | Via |
|------|----|-----|
| Device | Site | `Device.site.id` |
| Device | Room | `Device.room.id` |
| Device | Tag | `Device.lensTags[].id` |
| Device | Device | `Device.containers[].id` — a contained device needs its container |
| Room | Site | `Room.site.id` |
| Room | Tag | `Room.tags[].id` |
| Site | Tag | `Site.tags[].id` |
| Policy | Device | `Policy.deviceId` |
| Policy | Site | `Policy.siteId` |

Dependents (▼) are exactly the reverse index of that table, built once after the
fetch.

Four things about this table are worth stating because they are not obvious:

- **`Device.containers` is a real dependency.** A device can be contained by
  another device (a controller inside a room system). The cascade must follow
  it, or selecting a controller would miss the system it belongs to.
- **`Device.contains` is the same relation read backwards**, and is therefore
  *not* a second edge. It is already what the reverse index produces from
  `containers`. Adding both would double-count every containment pair.
- **Policies are the exception, again.** There is no `Device.policy` field —
  only `supportsPolicies: Boolean`. The link lives on `Policy.deviceId` and
  `Policy.siteId` as plain strings. So "the policies for this device" is only
  answerable by scanning every policy, which is a second reason the policy list
  must be loaded eagerly.
- **No reference is mandatory.** `Device.site` and `Room.site` are nullable, and
  the non-null markers on `rooms`/`tags`/`lensTags` only promise the list itself
  is non-null, not that it has entries. A device with no site genuinely has no
  site dependency, and the tool must show that rather than inventing one.

**Deliberately excluded**, so a builder does not think they were overlooked:
`Device.peers` and `Device.connections` (peer relations, not dependencies —
neither record requires the other to exist), `Device.user -> User`,
`Device.groupMembership` and `Device.proxyAgentId`. The last three point outside
the five types in scope; `User` and group records are never fetched, so
including them would produce rows that can only ever render as unresolvable.
`Policy.groupId`, `Policy.policyFamilyId` and `Policy.deviceModelUuid` are
excluded for the same reason — there is no `Group` type in this schema at all.

### Scope of policies

*My call:* one `getPolicies(tenantId: $tid)` call, no per-scope loop. The field
also accepts `deviceId`, `siteId`, `groupId`, `deviceModel`, `policyFamilyId`
and `policyScope`, and sibling entry points exist (`getPolicyList`,
`getAutoCreatedPolicies`, `getDeviceModelPoliciesForFamily`). Whether a bare
`tenantId` call returns every scope in one shot is **an assumption to verify on
the first real run** against a live tenant; if it does not, query #6 becomes a
loop over `policyScope` values and the per-type completeness flag already has
somewhere to record the difference.

Because group- and model-scoped policies reference records this tool does not
load, they are expected to show an unresolved target as their **normal** state,
displayed as their `policyDeploymentScope` value rather than as a dangling-
reference warning. Only a device- or site-scoped policy whose target id is
missing from the loaded set is a genuine dangling reference.

### Closures

Both directions are computed as a transitive closure on the edge table, each as
a **pure** traversal that never mixes directions — a dependents walk only ever
follows reverse edges. That matters: the reverse walk from a Site reaches its
rooms, its devices and its policies, but never a Tag, because no Tag needs a
Site.

The reverse direction can still legitimately be broad. Selecting a Site pulls in
everything inside it, which is correct and is exactly what the user asked to
see; selecting a Tag that a Site carries transitively pulls in that Site's whole
contents, which is also correct but much noisier. *My call:* compute ▼ fully,
but **show hop 1 in full and collapse everything deeper into a count** —
`▼ used by (3 direct, 47 total)` — with the deeper records reachable by
expanding. In the inventory list, hop 1 gets the solid `▼` and deeper hops a
dim `▽`, so breadth is visible without flooding. ▲ is shown in full at every
hop, because it is bounded and because it is the set a later migration would
actually need.

Each entry is labelled with the hop that pulled it in. A record reached by
several routes is **one row carrying several route labels**, not one row per
route, and the header counts distinct records — so selecting Device-42 shows
Site Berlin once, annotated `← site, via room`, and counts it once.

An id that resolves to no loaded record is shown as a dangling reference, not
dropped.

### The screen

Chosen cascade style: **both directions, drawn differently** (the user's "C").
Marks appear in the inventory list itself, not only in a side panel — seeing
other rows light up on click is the point of the tool.

```
┌─ Tenant: Acme Corp (acme-1234) ─── 312 devices · 14 sites · 28 rooms · 9 tags · 11 policies ──┐
│ ┌─ Inventory ───────────────────┐ ┌─ Device-42 ─────────────────────────────────┐ │
│ │ ▾ Sites (14)                  │ │ id        dev-42-aaaa                       │ │
│ │  ▲  Berlin HQ          42 dev │ │ name      Device-42                         │ │
│ │     Munich              8 dev │ │ site      Berlin HQ                         │ │
│ │ ▾ Rooms (28)                  │ │ room      3.14 Standup                      │ │
│ │  ▲  3.14 Standup       Berlin │ │ lensTags  mtr, finance                      │ │
│ │     4.01 Boardroom     Berlin │ │ containers —                                │ │
│ │ ▾ Tags (9)                    │ ├─ Cascade ───────────────────────────────────┤ │
│ │  ▲  mtr               31 dev  │ │ ▲ needs (4)                                 │ │
│ │  ▲  finance            7 dev  │ │    Site   Berlin HQ      ← site, via room   │ │
│ │ ▾ Devices (312)               │ │    Room   3.14 Standup   ← room             │ │
│ │  ●  Device-42         Berlin  │ │    Tag    mtr            ← lensTags         │ │
│ │     Device-43         Berlin  │ │    Tag    finance        ← lensTags         │ │
│ │ ▾ Policies (11?)              │ │ ▼ used by (1)                               │ │
│ │  ▼  MTR Baseline      device  │ │    Policy MTR Baseline   ← deviceId         │ │
│ └───────────────────────────────┘ └─────────────────────────────────────────────┘ │
│ ● sel  ▲ selection needs this  ▼ this needs selection  ▽ indirectly  / search  q │
└───────────────────────────────────────────────────────────────────────────────────┘
```

- Left: the inventory, grouped by type, groups collapsible, counts in the
  header. Rows carry the cascade marks.
- Right top: every field of the focused record, including the empty ones — an
  absent reference is information.
- Right bottom: the two closures, each entry naming the field that pulled it in.
- `Policies (11?)` — the `?` is the per-type completeness marker from
  *Completeness* above; `getPolicies` cannot prove it returned everything.
- The `▼ used by` count collapses to a single number when every dependent is at
  hop 1, and only splits into `(N direct, M total)` when deeper hops exist.
- The legend is always on screen, phrased so the direction cannot be misread:
  `▲ selection needs this` / `▼ this needs selection`. ▲ and ▼ differ by glyph
  *and* by colour, so the distinction survives a monochrome terminal.
- `/` filters the inventory; `q` quits; arrows and mouse both move the focus.

### Tech stack

- **Python 3.11+**, stdlib `urllib.request` for HTTP and `json` for parsing.
- **Textual** for the TUI — *my call*, since the interaction is mouse-first and
  it is the one toolkit where click targets and live row styling are not a
  fight. Declared in `requirements.txt`; it is the only runtime dependency.
- **unittest** for tests, run against snapshot fixtures so no test touches the
  network.

### File structure

| File | Responsibility |
|------|----------------|
| `config.py` | read and validate `config.toml`; refuse loose permissions |
| `api.py` | token exchange, the single read-only transport, the six queries, pagination |
| `model.py` | records → graph; the dependency table, the reverse index, the two closures |
| `app.py` | Textual UI: inventory list, detail pane, cascade pane, marks |
| `main.py` | argument handling, fetch progress, wiring |
| `tests/` | `test_config.py`, `test_api.py`, `test_model.py`, `test_app.py`, fixture snapshot |

## What's left to the builder

- Exact Textual widgets and layout mechanics; which widget backs the inventory
  list.
- The colour tokens, within the constraint that ▲/▼ differ by glyph as well.
- Keybindings beyond `/` and `q`.
- Test file organisation and fixture size.
- Whether pagination helpers share one generic driver or stay three small loops.
