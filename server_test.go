package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func get(t *testing.T, h http.Handler, host, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Host = host
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type viewRow struct {
	Key, Name string
	Synthetic bool
}
type viewGroup struct {
	Header string
	Rows   []viewRow
	Groups []viewGroup
}

// viewPaths flattens view groups to "header / header / …: key" lines, in tree order.
func viewPaths(gs []viewGroup, prefix string) []string {
	var out []string
	for _, g := range gs {
		if g.Groups == nil {
			for _, r := range g.Rows {
				out = append(out, prefix+g.Header+": "+r.Key)
			}
			continue
		}
		out = append(out, viewPaths(g.Groups, prefix+g.Header+" / ")...)
	}
	return out
}

type viewResp struct {
	TenantLine, Legend string
	Groups             []viewGroup
}
type cascadeEntry struct {
	Key, Glyph, Type, Name string
	Hop                    int
	Synthetic, Dangling    bool
	Routes                 []string
}
type cascadeResp struct {
	Header  string
	Entries []cascadeEntry
}
type recordResp struct {
	Title     string
	Detail    [][2]string
	Synthetic bool
	Needs     cascadeResp
	UsedBy    cascadeResp
	Marks     map[string]string
}

const host = "127.0.0.1:4321"

func getJSON(t *testing.T, h http.Handler, path string, out any) {
	t.Helper()
	w := get(t, h, host, path)
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatal(ct)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func fixtureHandler(t *testing.T) http.Handler {
	t.Helper()
	s := loadFixture(t)
	g := mustGraph(t, s)
	return NewHandler(g, OpenTicks(g, s, filepath.Join(t.TempDir(), "migration.json"), false), "tok", 4321)
}

// testHandler serves g with ticks kept in a fresh migration.json.
func testHandler(t *testing.T, g *Graph) http.Handler {
	t.Helper()
	s := &Snapshot{Tenant: g.Tenant, Tables: map[string]any{}}
	return NewHandler(g, OpenTicks(g, s, filepath.Join(t.TempDir(), "migration.json"), false), "tok", 4321)
}

func TestWrongTokenIs404AndWrongHostIs403(t *testing.T) {
	h := fixtureHandler(t)
	eq(t, get(t, h, host, "/tok/").Code, 200)
	eq(t, get(t, h, "localhost:4321", "/tok/").Code, 200)
	for _, p := range []string{"/nope/", "/", "/tok", "/tok/api/nothing", "/nope/api/view"} {
		eq(t, get(t, h, host, p).Code, 404)
	}
	for _, hst := range []string{"evil.example:4321", "127.0.0.1:9", "127.0.0.1", "localhost.evil:4321"} {
		eq(t, get(t, h, hst, "/tok/").Code, 403)
		eq(t, get(t, h, hst, "/nope/").Code, 403)
	}
}

func headers(v viewResp) []string {
	var out []string
	for _, g := range v.Groups {
		out = append(out, g.Header)
	}
	return out
}

func TestViewMatchesTheFixture(t *testing.T) {
	g := fixtureGraph(t)
	var v viewResp
	getJSON(t, testHandler(t, g), "/tok/api/view", &v)
	eq(t, v.TenantLine, TenantLine(g.Tenant, g.Counts(), g.IncompleteTypes()))
	eq(t, v.Legend, Legend)
	eq(t, headers(v), []string{"Sites (2)", "Rooms (3)", "Tags (2)", "Devices (7)", "Policies (4?)", "Device groups (1)", "Users (1?)", "User groups (1?)", "Resource files (1)"})
	eq(t, v.Groups[0].Rows, []viewRow{{"Site:site-b", "Aachen Lab", false}, {"Site:site-a", "Berlin HQ", false}}) // by name
	if !slices.Contains(viewPaths(v.Groups[3:4], ""), "Devices (7) / BT Adapter Family (1) / BT700 (1): Device:dev-1") || v.Groups[3].Rows != nil {
		t.Fatalf("devices must come as family / model groups only: %+v", v.Groups[3])
	}
	// Policies: where they are assigned, then device family, then model.
	eq(t, viewPaths(v.Groups[4:5], ""), []string{
		"Policies (4?) / DEVICE GROUP (1) / (any family) (1) / (any model) (1): Policy:pol-group",
		"Policies (4?) / SITE (1) / (any family) (1) / (any model) (1): Policy:pol-site",
		"Policies (4?) / DEVICE USER GROUP (1) / BT Adapter Group (1) / BT700 (1): Policy:ugp-bt",
		"Policies (4?) / INDIVIDUAL DEVICE (1) / BT Adapter Group (1) / BT700 (1): Policy:pol-1",
	})
}

func TestViewFilterKeepsIncompleteMarks(t *testing.T) {
	var v viewResp
	getJSON(t, fixtureHandler(t), "/tok/api/view?filter=POL-1", &v) // case-insensitive
	eq(t, headers(v), []string{"Sites (0)", "Rooms (0)", "Tags (0)", "Devices (0)", "Policies (1?)", "Device groups (0)", "Users (0?)", "User groups (0?)", "Resource files (0)"})
	eq(t, len(v.Groups[3].Groups), 0)
	eq(t, viewPaths(v.Groups[4].Groups, ""), []string{"INDIVIDUAL DEVICE (1) / BT Adapter Group (1) / BT700 (1): Policy:pol-1"})
}

func TestRecordCarriesMarksDetailAndBothCascades(t *testing.T) {
	var r recordResp
	getJSON(t, fixtureHandler(t), "/tok/api/record?key="+url.QueryEscape("Site:site-a"), &r)
	eq(t, r.Title, "Site  Berlin HQ")
	eq(t, []string{r.Marks["Site:site-a"], r.Marks["Room:room-1"], r.Marks["Tag:tag-mtr"], r.Marks["Policy:pol-1"]}, []string{"●", "▼", "▲", "▽"})
	eq(t, r.Needs.Header, "▲ needs (1)")
	eq(t, r.Detail[1], [2]string{"name", "Berlin HQ"})
	if !strings.HasPrefix(r.UsedBy.Header, "▼ used by (") {
		t.Fatal(r.UsedBy.Header)
	}
	var pol cascadeEntry
	for _, e := range r.UsedBy.Entries {
		if e.Key == "Policy:pol-1" {
			pol = e
		}
	}
	eq(t, pol, cascadeEntry{"Policy:pol-1", "▽", "Policy", "pol-1", 2, false, false, []string{"via device"}})
	var d recordResp
	getJSON(t, fixtureHandler(t), "/tok/api/record?key="+url.QueryEscape("Device:dev-dangling"), &d)
	eq(t, d.Needs.Entries, []cascadeEntry{{"Site:site-missing", "▲", "", "Site:site-missing", 1, false, true, []string{"site"}}})
}

func TestUnknownRecordIs404(t *testing.T) {
	h := fixtureHandler(t)
	eq(t, get(t, h, host, "/tok/api/record?key=Site:nope").Code, 404)
	eq(t, get(t, h, host, "/tok/api/record").Code, 404)
}

func TestRecordEndpointRoundTripsAwkwardKeys(t *testing.T) {
	g := mustGraph(t, edited(t, "set", "policies", `[{"name": "a"}]`, "add", "devices", `[{"id": "dev-1", "name": "twin"}]`,
		"add", "sites", `[{"id": "x y&z", "name": "odd"}]`))
	h := testHandler(t, g)
	for k, title := range map[string]string{"Policy:<no id>": "Policy  a", "Device:dev-1#2": "Device  twin", "Site:x y&z": "Site  odd"} {
		var r recordResp
		getJSON(t, h, "/tok/api/record?key="+url.QueryEscape(k), &r)
		eq(t, r.Title, title)
	}
}

func TestPageAndJSONAreUTF8(t *testing.T) {
	h := testHandler(t, mustGraph(t, edited(t, "add", "sites", `[{"id": "muc", "name": "Büro München"}]`)))
	w := get(t, h, host, "/tok/")
	eq(t, w.Header().Get("Content-Type"), "text/html; charset=utf-8")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Fatal("no CSP:", csp)
	}
	var v viewResp
	getJSON(t, h, "/tok/api/view?filter="+url.QueryEscape("büro"), &v)
	eq(t, v.Groups[0].Rows, []viewRow{{"Site:muc", "Büro München", false}})
}

func page(t *testing.T) string {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPageIsServedFromTheEmbeddedFile(t *testing.T) {
	eq(t, get(t, fixtureHandler(t), host, "/tok/").Body.String(), page(t))
}

func TestPageReferencesNothingExternal(t *testing.T) {
	// The one link to the author's site is followed only by a click, and leaves the page (and its token) alone.
	site := `<a href="https://www.vonjunge.dev" target="_blank" rel="noopener noreferrer">www.vonjunge.dev</a>`
	eq(t, strings.Count(page(t), site), 1)
	p := strings.Replace(page(t), site, "", 1)
	for _, bad := range []string{"http://", "https://", "//cdn", "<link", `src="http`, "@import"} {
		if strings.Contains(p, bad) {
			t.Error("page contains", bad)
		}
	}
}

func TestPageNeverWritesDataAsHTML(t *testing.T) {
	p := page(t)
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"} {
		if strings.Contains(p, bad) {
			t.Error("page uses", bad)
		}
	}
}

// The page tells a nested group (Devices, Policies) from the others by "groups" being an array; an empty filter result must keep
// both arrays, or the page throws on the missing one.
func TestEmptyGroupsStillCarryTheirArrays(t *testing.T) {
	body := get(t, fixtureHandler(t), host, "/tok/api/view?filter=zzz").Body.String()
	for _, want := range []string{`{"header":"Sites (0)","rows":[],"groups":null}`, `{"header":"Devices (0)","rows":null,"groups":[]}`, `{"header":"Policies (0?)","rows":null,"groups":[]}`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}

// Cascade entries are buttons, so they can be reached with Tab like the tree rows.
func TestCascadeEntriesAreKeyboardReachable(t *testing.T) {
	if !strings.Contains(page(t), `el("button", "entry link")`) {
		t.Fatal("linked cascade entries are not buttons")
	}
}

func post(t *testing.T, h http.Handler, path, ctype, origin, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewReader([]byte(body)))
	req.Host = host
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type tickResp struct {
	Selected []string
	Included []struct {
		Key, Type, ID, Name, Why string
		Missing, Implied         bool
	}
	MayBeIncomplete bool
	Path, Blocked   string
	SaveError       string
	Error           string
}

func decodeTick(t *testing.T, w *httptest.ResponseRecorder) tickResp {
	t.Helper()
	var r tickResp
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return r
}

const tickDev1 = `{"key":"Device:dev-1","ticked":true}`

func TestTickEndpointTicksAndReportsTheSet(t *testing.T) {
	h := fixtureHandler(t)
	w := post(t, h, "/tok/api/tick", "application/json", "", tickDev1)
	eq(t, w.Code, 200)
	r := decodeTick(t, w)
	eq(t, r.Selected, []string{"Device:dev-1"})
	found := false
	for _, x := range r.Included {
		if x.Key == "Site:site-a" {
			found = x.Why == "needed by Device-42" && x.Implied
		}
	}
	if !found || !r.MayBeIncomplete {
		t.Fatalf("%+v", r)
	}
	var m tickResp
	getJSON(t, h, "/tok/api/migration", &m)
	eq(t, m.Selected, []string{"Device:dev-1"})
	eq(t, len(m.Included), len(r.Included))
}

func TestTickRefusesCrossSiteRequests(t *testing.T) {
	h := fixtureHandler(t)
	eq(t, post(t, h, "/tok/api/tick", "text/plain", "", tickDev1).Code, 403)
	eq(t, post(t, h, "/tok/api/tick", "", "", tickDev1).Code, 403)
	eq(t, post(t, h, "/tok/api/tick", "application/json", "https://evil.example", tickDev1).Code, 403)
	eq(t, get(t, h, host, "/tok/api/tick").Code, 405)
	var m tickResp
	getJSON(t, h, "/tok/api/migration", &m)
	eq(t, len(m.Selected), 0)
	eq(t, post(t, h, "/tok/api/tick", "application/json; charset=utf-8", "http://127.0.0.1:4321", tickDev1).Code, 200)
	eq(t, post(t, h, "/tok/api/migration", "application/json", "", tickDev1).Code, 405)
	eq(t, post(t, h, "/tok/api/tick", "application/json", "", `{"key":`).Code, 400)
}

func TestTickOnABlockedFileIs409(t *testing.T) {
	g := fixtureGraph(t)
	m := filepath.Join(t.TempDir(), "migration.json")
	os.WriteFile(m, []byte(`{"tenant": {"id": "other"}, "selected": []}`), 0o600)
	tk := OpenTicks(g, &Snapshot{Tenant: g.Tenant}, m, false)
	w := post(t, NewHandler(g, tk, "tok", 4321), "/tok/api/tick", "application/json", "", tickDev1)
	eq(t, w.Code, 409)
	if r := decodeTick(t, w); !strings.Contains(r.Blocked, "other") {
		t.Fatal(r)
	}
}

func TestExportCarriesTheTicks(t *testing.T) {
	h := fixtureHandler(t)
	post(t, h, "/tok/api/tick", "application/json", "", tickDev1)
	w := get(t, h, host, "/tok/api/export")
	eq(t, w.Code, 200)
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="Fixture-Tenant-`) || !strings.HasSuffix(cd, `.snapshot.json"`) {
		t.Fatal(cd)
	}
	s, err := LoadSnapshot(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	_, sel, err := ParseTicks(s.Migration)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, sel, []string{"Device:dev-1"})
}

func TestExportFilenameIsSafe(t *testing.T) {
	for in, want := range map[string]string{`a/b"c`: "a-b-c", "../x": "x", "Büro": "B-ro", "": "lens-dump", "Acme Corp": "Acme-Corp"} {
		eq(t, safeName(in), want)
	}
}

func TestPageHasCheckboxesAndExport(t *testing.T) {
	p := page(t)
	for _, want := range []string{`type = "checkbox"`, `"api/tick"`, `"api/export"`, `"api/migration"`, `<button id="export" type="button">Export</button>`} {
		if !strings.Contains(p, want) {
			t.Error("page lacks", want)
		}
	}
}

// A ticked key that is not in the data has no tree row: the page must still name it and let it be unticked;
// tick answers must not overwrite newer ones, and a tick must not re-fetch (and so drop) a row click.
func TestPageHandlesMissingTicksAndTickRaces(t *testing.T) {
	p := page(t)
	for _, want := range []string{"not in data: ", "tickSeq", "migrationWhy(", "cb.dataset.synthetic"} {
		if !strings.Contains(p, want) {
			t.Error("page lacks", want)
		}
	}
	if strings.Contains(p, "if (state.sel) select(state.sel)") {
		t.Error("a tick still re-selects the record")
	}
}

func TestTickEndpointTakesSeveralKeys(t *testing.T) {
	h := fixtureHandler(t)
	w := post(t, h, "/tok/api/tick", "application/json", "", `{"keys":["Device:dev-1","Tag:tag-fin"],"ticked":true}`)
	eq(t, w.Code, 200)
	eq(t, decodeTick(t, w).Selected, []string{"Device:dev-1", "Tag:tag-fin"})
	w = post(t, h, "/tok/api/tick", "application/json", "", `{"keys":["Device:dev-1","Tag:tag-fin"],"ticked":false}`)
	eq(t, len(decodeTick(t, w).Selected), 0)
	eq(t, post(t, h, "/tok/api/tick", "application/json", "", `{"keys":["Device:nope"],"ticked":true}`).Code, 409)
}

// Group boxes (tick or untick everything under a type, family or model), a count of ticked records per group,
// and an "Untick all" that asks first.
func TestPageHasGroupBoxesCountsAndUntickAll(t *testing.T) {
	p := page(t)
	for _, want := range []string{"indeterminate", "keys: keys", `>Untick all</button>`, "confirm(", " in migration\""} {
		if !strings.Contains(p, want) {
			t.Error("page lacks", want)
		}
	}
}

// The view nests groups to any depth (Policies: level / family / model): the page must render them recursively.
func TestPageRendersNestedGroupsToAnyDepth(t *testing.T) {
	p := page(t)
	if !strings.Contains(p, "g.groups.flatMap(allKeys)") || !strings.Contains(p, "build(s)") || strings.Contains(p, "families") {
		t.Error("page does not render view groups recursively")
	}
}

// A group box sends every key under it at once: 3000 devices are about 140 KB of keys.
func TestAGroupTickOfThousandsOfKeysIsTaken(t *testing.T) {
	keys := make([]string, 3000)
	for i := range keys {
		keys[i] = fmt.Sprintf(`"Device:%08d-0000-4000-8000-000000000000"`, i)
	}
	body := `{"keys":[` + strings.Join(keys, ",") + `],"ticked":false}`
	eq(t, post(t, fixtureHandler(t), "/tok/api/tick", "application/json", "", body).Code, 200)
}

// A refused change says why, or the box just snaps back.
func TestARefusedTickSaysWhy(t *testing.T) {
	w := post(t, fixtureHandler(t), "/tok/api/tick", "application/json", "", `{"keys":["Device:nope"],"ticked":true}`)
	eq(t, w.Code, 409)
	eq(t, decodeTick(t, w).Error, "Device:nope is not in the data")
	if !strings.Contains(string(indexHTML), "new Error(m.error)") {
		t.Fatal("the page does not show why a tick was refused")
	}
}
