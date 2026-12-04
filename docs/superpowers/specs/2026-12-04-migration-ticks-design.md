# Migration ticks, export and drag-drop open — Design (short)

**Date:** 2026-12-04
**Status:** approved in conversation 2026-12-04 (each part below was agreed message by message)
**Builds on:** `2026-12-03-go-webui-design.md` (its anti-goals still hold: read-only towards Lens, decisions in Go, nothing loaded from the network, never present a partial result as complete).

## Intent

The user wants to mark, in the browser, the records to include in a **later migration**. Records a ticked record
depends on are ticked automatically, greyed out, and cannot be unticked. The selection must survive a restart, and
it must be shareable: export the current data with its ticks as one file, send it to someone, who opens it in their
own binary and sees (and may change) what was ticked.

Done already in this conversation (not part of this design's work): the tree starts fully collapsed; a non-empty
filter opens every group; clearing it collapses again except for the path to the selection.

## What gets ticked implicitly (agreed)

From the user's point of view a device depends on the policies that make it behave the way it does. So the
migration set of a selection is the closure over two kinds of step:

1. **Needs:** every forward edge of a non-Policy record (site, room, tags, containers, device groups, user, user
   groups…), transitively — the ▲ list.
2. **Policies that apply to it:** for every record in the set, every Policy with an edge pointing at it (`deviceId`,
   `siteId`, `groupId`, `deviceModel`, `policyFamilyId`).

A Policy's own edges are **never** followed: a policy, ticked or pulled in, brings no devices, sites or groups
(otherwise one X52 pulls the family policy and through it every X32/X52). Ticking a policy alone gives just that
policy (agreed: fine that it then targets nothing in the new tenant). What *uses* a record, other than policies,
never comes along (ticking a site does not tick its rooms or devices).

The browsing marks (▲ ▼ ▽) and cascades stay exactly as they are; this rule is only for the ticks.

## Behaviour

- Every tree row gets a checkbox. Explicit tick = checked and enabled. Implied (by any other tick) = checked and
  **disabled**, whether or not it was also ticked explicitly. Above the tree: count of explicit ticks and of
  records in the set, "— may be incomplete" when Policies are unproven and the set holds a Device, Site or Device
  group (an unreturned policy could apply to it), and the **Export** button.
- *(Builder's call)* The detail pane shows the selected record's migration status: "selected", "needed by <name>"
  or "applies to <name>" (the record it was first reached through, breadth-first from the explicit ticks).
- **Export** downloads one file: the current data (as `--save-snapshot` writes it) plus a `migration` section.
  Name: `<tenant name>-<YYYY-MM-DD>.snapshot.json`, tenant name reduced to `[A-Za-z0-9._-]`.
- **Drag-drop open:** a single positional argument is taken as `--snapshot` (Windows passes a file dropped on the
  exe that way). Both a positional file and `--snapshot` → error.
- **Where ticks are saved**, rewritten on every click and read at start:
  - `--migration FILE` if given;
  - else, when a snapshot file was opened, **that file** (snapshot plus `migration` section);
  - else `migration.json` beside the exe.

## Format

The `migration` section and `migration.json` have the same shape:

```json
{
  "tenant": {"id": "…", "name": "…"},
  "selected": ["Device:…", "Site:…"],
  "included": [{"key": "…", "type": "…", "id": "…", "name": "…", "why": "selected | needed by X | applies to X", "missing": false, "implied": false}],
  "mayBeIncomplete": true
}
```

Only `selected` is read back; `included` is recomputed from the data, so implied ticks always match it. In a
snapshot the section is the last top-level key, after `complete`, and is **omitted when nothing is ticked**, so
such a file stays byte-identical to the Python version's. A snapshot without the section loads with nothing ticked.

## Anti-goals and safety (builder's calls, from the agreed points)

- **Nothing is sent to Lens.** The new write path is local files only.
- **No silent loss.** A selected key not in the data stays in `selected` and appears in `included` with
  `missing: true` ("not in snapshot"); a needs edge to a missing record is listed the same way.
- **No cross-tenant mixing.** A ticks file whose `tenant.id` differs from the data's tenant is **not loaded and not
  overwritten**: the page shows a banner naming both tenants and the checkboxes are disabled (use `--migration` to
  pick another file). A ticks file that is not valid JSON or not the shape above is a startup error, never
  overwritten.
- **No half-written files.** Every save writes a temporary file in the same folder, mode 0600, then renames it over
  the target. A failed save is shown on the page; the ticks stay in memory.
- **No cross-site writes.** Ticking is `POST /<token>/api/tick` with `Content-Type: application/json` (a cross-origin
  page cannot send that without a CORS preflight, which is never answered), plus the existing token and Host checks;
  a request whose `Origin` header is present and not the page's own is refused.

## Approaches

| | Approach | Verdict |
|---|---|---|
| A | Closure and ticks in Go, page draws and posts clicks | **picked**: same rule as the spec's anti-goal "browser holding the decisions"; testable in Go |
| B | Compute the closure in JS from the record endpoint | rejected: puts a decision in untested JS |
| C | Ticks only in `localStorage` | rejected: lost on another browser/machine, cannot be exported or shared |

For sharing, "ticks go back into the opened file" was picked over "an opened file is read-only, changes go to the
recipient's own `migration.json`", so the file stays self-contained and can be sent back.

## Non-goals

The migration itself; ticking from the cascade lists; a list view of the whole set (the file has it); merging two
people's ticks.

## Left to the builder

JSON shapes of the new endpoints, how the page refreshes after a tick, file split.
