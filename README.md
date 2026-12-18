# lens-dump

*[Deutsche Fassung](README.de.md)* · [www.vonjunge.dev](https://www.vonjunge.dev)

> **Disclaimer:** This project is not affiliated with HP Inc., Poly or any of their subsidiaries, and is neither supported nor endorsed by them. It is an independent, unofficial example that illustrates the use of the HP Poly Lens API with a concrete use case (GraphQL API Access).

A read-only tool that pulls one Poly Lens tenant's records over GraphQL and shows, in your browser, which records depend on which. It never writes to the tenant: every request goes through one function that refuses anything but a plain `query`. **Users are never read** (see *First run*).

It is one executable per platform. It fetches the tenant, then serves the page on `127.0.0.1` only, behind a random per-run token in the URL, and opens your default browser on it. The page loads nothing from the network.

## Build

Go 1.27 or later. Nothing else is needed: Windows and macOS binaries cross-compile from Linux.

    ./build.sh      # → dist/lens-dump-windows-amd64.exe, dist/lens-dump-linux-amd64, dist/lens-dump-darwin-arm64

`build.sh` uses whatever `GO=` names, else `go` from `PATH`, else `~/.local/go/bin/go`. The version it stamps in (`lens-dump --version`) is `VERSION=` if set, else
`git describe --tags --always --dirty`. `dist/` is gitignored.

**Releases:** pushing a tag that starts with `v` (`git tag v1.0.0 && git push origin v1.0.0`) runs
`.forgejo/workflows/release.yml` on the Forgejo instance: it runs the tests, builds the three binaries and
publishes them with a `SHA256SUMS` file as the release of that tag; `--version` prints the tag. It needs a Forgejo Actions runner; the
workflow asks for the label `docker`. Push the tag rather than creating the release in the web UI first: the
workflow creates the release itself and replaces one that already exists for that tag, its notes and files included, so a
failed run can simply be re-run.

## Credentials

There is no configuration file. A live run asks for three values in the console window each time it starts:

    Tenant ID: …
    Client ID: …
    Client secret:        (what you type is not shown)

Pasting works (right-click or Ctrl+V in the Windows console). The values are kept in memory only: never written to a file, never shown on the page, never part of an export, and gone when the program closes. Opening a snapshot file asks for no credentials. A wrong value fails at the token exchange (`token exchange failed: HTTP 401 …`); start it again. Input piped in (not a console) is read line by line: `yes` for the disclaimer (see *Run*), then the three values in the same order.

**Git Bash (mintty) and IDE run windows are not consoles:** there the secret shows as you type it, and the program says so before asking. Double-click the exe, run it from cmd or PowerShell, or in Git Bash start it with `winpty lens-dump-windows-amd64.exe`.

The token and GraphQL endpoints are built in. The region is read from the tenant itself (`tenant.region.id`) and passed to `deviceSearch`, whose own default is `US-1`: without it an `EU-1` tenant reads 0 devices with no error.

## Run

Double-click `lens-dump-windows-amd64.exe` (or run the binary from a terminal). A console window shows the disclaimer and asks whether you agree, then asks for the credentials, shows the fetch progress, and the page opens in your browser. Close the console window (or press Ctrl+C) to stop it. If it fails, the console shows why and waits for Enter before closing. A live fetch that fails, or that had to leave
a device out (see *Proxy*, *Devices the API refuses*), also writes `lens-dump-error.log` beside the program: one line per
API request with its time, step and page size, the HTTP status, how long it took, the API's cost headers (or `missing`),
and the API's error messages, codes and field paths. After an `Authorization failed` it also asks the API what is left
of the cost balance (`calculateQueryCost`) and logs the answer. The log holds no credentials, tokens or tenant ID, and
of the records only the ids of devices the API refused. It does hold the API's error messages word for word: those seen
so far name no record, but have a look before you send the log to whoever helps find the cause.

**Disclaimer:** every start shows the disclaimer above, in German and English, and goes on only after `yes` (or `y`, `ja`, `j`), also when it opens a snapshot file. With `no` (or `n`, `nein`), or no input at all, it stops before it opens, fetches or serves anything. The answer is not remembered. `--help` and `--version` do not ask.

The binary is not code-signed, so Windows SmartScreen may warn the first time: **More info → Run anyway**.

    lens-dump                                       # ask for the credentials, fetch, open the page
    lens-dump --save-snapshot acme.snapshot.json    # fetch, save the raw records, then browse
    lens-dump --snapshot acme.snapshot.json         # browse a saved snapshot: no credentials, no network

| Flag | Meaning |
|------|---------|
| `--snapshot FILE` | load a saved snapshot instead of fetching. The page's top line names the tenant the snapshot came from |
| `--save-snapshot FILE` | write the raw fetched records as JSON, readable by you only (also works together with `--snapshot`, to copy one). The ticks are kept in it from then on |
| `--allow-count-mismatch` | see *First run*: continue past a device-count disagreement, marking Devices incomplete |
| `--insecure` | do not check TLS certificates, for a network that inspects TLS; see *Proxy* |
| `--no-browser` | do not open a browser, only print the URL (for a remote shell, or if opening fails) |
| `--migration FILE` | where the migration ticks are kept; see *Marking records for a migration* |
| `--version` | print the version (the release tag) and exit |
| `FILE` (no flag) | the same as `--snapshot FILE`: on Windows, drop a snapshot file on the exe to open it |

The URL is always printed. It is only reachable from your own machine, and only with the token in it. On a Linux or macOS machine that other people are logged in to at the same time, they can read the URL, token included, from the browser's command line (`ps`) and open the page too: run it on your own machine.

The tree nests Devices by family, then model. Policies are nested by where they are assigned, then by the device family (`policyFamilyId`) and model (`deviceModel`) they are for:

| Group | `policyDeploymentScope` |
|-------|-------------------------|
| TENANT | `GLOBAL`, `DEVICE_MODEL`, `FAMILY_MODEL` |
| DEVICE GROUP | `GROUP`, `FAMILY_GROUP` |
| SITE | `SITE`, `FAMILY_SITE` |
| DEVICE USER GROUP | none: these come from `userGroupsForTenant.policies` (`type: user_group`), see below |
| INDIVIDUAL DEVICE | `DEVICE` |

Any other scope shows under its own name, after these groups. A user group's policies are not returned by
`getPolicies`; they come with the user group and carry only `id`, `name`, `type` and `priority` (checked live
2026-12-13; `getPolicyById` would have more but refuses an API client). Their model is read from the name: the
longest model of the tenant the name starts with ("BT700 Device User Group(usr_grp2) Update Policy" → BT700). A
renamed one, or one for a model no device or policy of the tenant has, lands in "(any model)".

A policy that names no family takes it from its device, else from the tenant's devices of its model; "(family unknown)" means no device of that model is in the tenant. "(any family)" and "(any model)" hold the policies that name none, such as a family policy (any model of the family). Unknown buckets sort last.

On the page: click a record (in the tree or in either list on the right) to select it. That marks the records it **needs** (`▲`) and the records that **need it** (`▼` direct, `▽` indirect) in the tree. "used by" shows the direct records with an "… N more (expand)" link for the rest. `/` jumps to the name filter, Esc clears it. To re-fetch, close and start it again.

## Marking records for a migration

Every record in the tree has a checkbox. Tick the records you want to take along in a later migration. What a ticked
record depends on is ticked too, greyed out, and cannot be unticked while that tick stands:

- everything it **needs**, all the way down: a device brings its site, room, tags, device groups and the device it
  sits in;
- every **policy that applies** to it or to any of those: the device's own policies, its model and family policies,
  the policies on its site and on its device groups, and the `GLOBAL` policies for it. Of those a device brings only the ones
  for its model or family (`policyFamilyId`), or none named: a TC10 does not bring the Studio X52
  settings of the site it shares. A ticked site, device group or user group brings all of its policies. A device is expected to behave
  the same after a migration;
- **not the policies of user groups:** which device belongs to which user group depends on its user, and users are not
  read. Tick the user group, or its policies (*DEVICE USER GROUP*), yourself;
- every **resource file** those policies use (a background image, a config file): see *First run* for how a policy is
  linked to a file.

A policy brings only the resource files it uses: ticking a policy gives that policy and its files, and a family policy pulled in by one Studio
X52 does not pull in every other X52. What merely *uses* a record does not come along: ticking a site does not tick
its rooms or devices, and ticking a resource file gives just that file. A record whose id lens-dump had to make up (`[id synthesised]`) cannot be ticked itself: a
later snapshot may give that id to another record; it still comes along when a ticked record needs it. Policies can never be proven complete (see *First run*), so the count above the tree says
"may be incomplete" whenever the list holds a device, site or device group. Hover a greyed box, or select the record,
to see why it is in ("needed by …", "applies to …").

Every group in the tree (a type, a device family or model, a policy group, family or model) has a box too: it ticks everything under it that is not
in yet, or, when all of it is in, unticks what under it was ticked (records another tick pulls in stay). It is half
ticked when only some of the group is in, and the group says how many of its records are in the migration
("· 3 in migration"). While a filter is typed, a group box acts on the records shown. **Untick all** (above the tree)
empties the list after asking.

**Where the ticks are kept** (saved on every click, read at start):

1. `--migration FILE` if given;
2. else, when a snapshot is saved with `--save-snapshot`, **that new file** ("save as": a copy carries the ticks it
   was copied with, a live run takes over the ticks in `migration.json`), so reopening it shows them;
3. else, when a snapshot file was opened, **that file itself** (a `migration` section is added to it);
4. else `migration.json` beside the exe.

A ticks file (or a snapshot's `migration` section) that cannot be read, or that belongs to another tenant, is neither
loaded nor overwritten: the page says why, the checkboxes are disabled, and browsing works as usual. **Export** then
gives a copy with no ticks. A ticked record that is no longer in the data stays in the list, marked missing.

**Sharing:** **Export** (above the tree) downloads the current data plus the ticks as one file,
`<tenant>-<date>.snapshot.json`. Send it to someone; they drop it on their exe (no credentials, no network) and see
the same ticks. Their changes are saved back into that file, so they can send it back. The file holds the tenant's
whole inventory, so only send it where the inventory may go. A snapshot with nothing ticked has no `migration`
section, the same format older snapshots have.

## Proxy

The tool uses the proxy from `HTTPS_PROXY` / `HTTP_PROXY` (and `NO_PROXY`) if set. If not, on Windows it uses the proxy from the Windows internet settings (`ProxyEnable`, `ProxyServer`, `ProxyOverride`). Automatic configuration scripts (PAC files, "Use setup script") are **not** supported: on such a network, set `HTTPS_PROXY=http://proxy:port` before starting it. If the first connection fails, the error says which proxy it went through, or "(no proxy found)".

**Networks that inspect TLS** present their own certificate instead of Lens's. If that certificate is not trusted on
your machine, the first connection fails with `certificate signed by unknown authority` (or a similar certificate error)
and the hint `see --insecure`. `--insecure` turns the certificate check off for the token exchange and every query, and
says so in the console before it asks for the credentials. **Whoever does the inspection can then read the client
secret and every record**, and so could anyone else on the way: use it only on a network whose inspection you trust,
and only for as long as you have to. The better fix is to have the inspection's root certificate installed on your
machine (IT usually does this on managed Windows PCs); the tool then works without `--insecure`.

**Query cost limit.** The API prices every query by its size and depth
([query cost model](https://api.lens.poly.com/docs/graphql/getting-started#query-cost-model)): one query may cost at
most 10,000 points, and all of them together 100,000 points per 60 seconds. Each response says what the query cost and
what is left. lens-dump uses that: before a query that the rest of the minute's balance cannot pay, it waits for the
reset. If a query is refused anyway for the balance (HTTP 429, or an error that speaks of a rate limit, query cost or
throttling), it waits for the reset and sends it again, at most 5 times. If one query alone costs more than 10,000
points (`GraphQL query cost of … exceeds maximum cost limit of 10000 points`), waiting does not help: lens-dump halves
that query's page size and asks again, until it fits; the devices then start over, as a page token only works with the
page size it came from. Checked live 2026-12-18: a page of 100 devices costs 2,301 points (43 pages a minute), and a
spent balance is answered with HTTP 429, `Query cost allowance has been exceeded …`. The console says each time (`API rate limit reached (…); waiting
13s, then asking again`). A large tenant takes a few minutes longer, but no longer fails for this.

**Devices the API refuses.** `Authorization failed` is not the cost limit: it is what the API answers for a record
the API client may not read (checked live 2026-12-18: `device(id:)` answers it for an unknown device). One such device
refuses its whole page of 100. lens-dump then tries a new access token once, and if the page is still refused, reads
that page's devices one by one. A device that stays refused is tried part by part (site, room, tags, containers, model,
device groups): what is refused is left out, or the whole device if even its id is. The console and
`lens-dump-error.log` name each such device by id and say what was refused, and Devices are marked incomplete (`?`).

## First run

Read this before the first live run; each point is a way a first run fails or, worse, looks like it worked.

- **Device-count check.** After fetching, `tenant.deviceCount` is compared with `deviceSearch`'s `totalCount`; a disagreement aborts and names both numbers. A `null` `totalCount` triggers the same abort (shown as `None`), and the message is then misleading: the server simply did not report a total. `--allow-count-mismatch` continues anyway and marks Devices incomplete (`?`) everywhere, but only use it once you have ruled out credentials that do not cover the whole tenant.
- **If the first run aborts with `fetch failed: devices: deviceSearch returned an error field (empty string)`**, the server is populating `deviceSearch.error` on success. Any non-null `error` is deliberately treated as a failed page, because a partial page cannot be told from a complete one. If this is what the server does, relax `devicePages` in `fetch.go` to abort only on a non-empty value.
- **Policies are assumed, not proven.** `getPolicies` refuses `tenantId` alone and answers one `policyScope` per call, so it is called once for each of the nine `PolicyDeploymentScope` values (`PolicyScopes` in `fetch.go`, as of 2026-12-03; a scope added server-side would go unfetched). No call offers paging, so Policies are always shown as `?`. A "used by" result is labelled "may be incomplete" when it contains a record of an incomplete type, or when the selected record or any record it reached is of a type an incomplete type could point at: with Policies unproven, that is any Device or Site, so a Room whose devices have no policy is still labelled (an unreturned policy could target one of them). A result no incomplete type can reach, such as an empty Room or Tag, or a Policy, carries no label.
- **Model- and family-scoped policies are linked by name, not id.** They carry no `deviceId`/`siteId`. A `DEVICE_MODEL` policy links every device whose `hardwareModel` equals its `deviceModel` ("Edge E450"); a `FAMILY_MODEL` policy links every device whose `model.hardwareFamily.policyFamilyId` equals its `policyFamilyId` ("Android Video Platform Group" covers Studio X32 and X52). Exact match only, and only under that scope: a `DEVICE` policy also carries its device's model and must not fan out. The family's display name (`hardwareFamily`, "Studio X Family Small") is a different taxonomy and does not match, and `deviceModelUuid` matched no `model.id` (checked live 2026-12-03). A policy for a model no device has, such as G7500, links nothing. A `GLOBAL` policy names no device, site or group: it links every device of the tenant, or every device of the model (`deviceModel`) or family (`policyFamilyId`) it names. That is **assumed, not seen**: no `GLOBAL` policy has been checked live. `SITE`, `FAMILY_SITE`, `GROUP` and `FAMILY_GROUP` policies are not linked by name: they link their site (`siteId`) or device group (`groupId`), and a device there brings only the ones for its model or family (see *Marking records for a migration*).
- **Users are never read.** No request asks for the tenant's users, how many there are, the user of a device or who uploaded a file, so none of that is shown, ticked, saved or exported. Names someone gave a device or a group are shown as they are, even if they contain a person's name. Versions up to v1.2.0 did read users, with name and email: a snapshot or `migration.json` they saved still opens, without its users, but **the old file itself keeps them** until it is saved again. Make a clean copy with `lens-dump --snapshot old.snapshot.json --save-snapshot new.snapshot.json` and delete the old one. Versions up to v1.2.0 cannot open a snapshot saved without users.
- **Device groups and user groups.** A device links to its device groups (`Device.groupMembership`); a `GROUP`/`FAMILY_GROUP` policy links its device group (`Policy.groupId`). Device groups are paged and proven complete. User groups come from `userGroupsForTenant`, which offers no paging, so like Policies they are always `?`. A user group's `policies` are fetched with it and become Policy records that apply to the user group (*DEVICE USER GROUP* above).
- **Resource files** are the files on the Lens resource page (names, sizes, when they were uploaded; never their contents), read with `getAllResourceFiles`. It pages by offset and reports a total, so the list is proven complete when the rows add up to it. A policy is linked to a file when one of its settings (`Policy.configurationAttributes`, also inside list and table values) holds the file's name, alone or as the last part of a path or URL; a longer name that merely ends the same way does not count. That rule is **assumed, not seen**: on the tenant checked (2026-12-04) no policy used a file. Setting values are **not kept**: they can hold passwords and keys, and a snapshot is sent to other people. Each setting keeps its name, and a value only as the name of the resource file it refers to; everything else is left out, along with any list left empty (also when an older snapshot holding values is opened). If a policy that does use a file shows no link, look up in Lens how that setting names the file, and adjust `namesFile` in `model.go`. A file used only outside policies (applied to a device directly) shows no link, as the API does not say so.
- **`--save-snapshot` writes the tenant's whole inventory.** The file is created readable by you only (on Windows, by the folder's permissions); name it `*.snapshot.json` (already gitignored) anyway.

A snapshot is raw API data with no derived state, so looking at the data again costs no API budget. A snapshot saved before device groups, users and user groups were added is refused (`not a lens-dump snapshot: missing key 'device_groups'`); fetch a new one. A snapshot saved before resource files were added still opens; its resource files show as `0?` (not read, rather than none).

## Tests

    go test ./...

