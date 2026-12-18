package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type m = map[string]any

type lensCall struct {
	field string
	vars  m
	auth  string
}

// fakeLens answers each query by its field name from per-field page lists.
type fakeLens struct {
	tenant     any
	pages      map[string][]any
	policies   map[string]any // policyScope -> getPolicies answer
	userGroups any
	nullTenant bool
	mu         sync.Mutex
	calls      []lensCall
	queries    []string
	denied     map[string]bool // fields (or policy scopes) answered with "Authorization failed"
	// badDevices: device id -> the field the API refuses on it, "" for the whole device. As seen live
	// (2026-12-18), device(id:) answers HTTP 403 "Authorization failed" for a device the client may not read.
	badDevices map[string]string
}

var lensFields = []string{"getAllResourceFiles", "sites", "roomData", "lensTagsPaginated", "deviceSearch", "groups"}

func (f *fakeLens) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/oauth/token" {
		f.calls = append(f.calls, lensCall{field: "token"})
		io.WriteString(w, `{"access_token": "tok"}`)
		return
	}
	var body struct {
		Query     string
		Variables m
	}
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	d.Decode(&body)
	q, v := body.Query, body.Variables
	f.queries = append(f.queries, q)
	record := func(field string) { f.calls = append(f.calls, lensCall{field, v, r.Header.Get("Authorization")}) }
	answer := func(data any) { json.NewEncoder(w).Encode(m{"data": data}) }
	if f.nullTenant {
		record("tenant")
		answer(m{"tenant": nil})
		return
	}
	deny := func(what string) bool {
		if f.denied[what] {
			json.NewEncoder(w).Encode(m{"errors": []any{m{"message": "Authorization failed"}}, "data": nil})
		}
		return f.denied[what]
	}
	refuse := func() {
		w.WriteHeader(403)
		json.NewEncoder(w).Encode(m{"errors": []any{m{"message": "Authorization failed", "path": []any{"device"}}}, "data": nil})
	}
	if strings.Contains(q, "device(id:") {
		record("device")
		id := fmt.Sprint(v["id"])
		if bad, ok := f.badDevices[id]; ok && (bad == "" || strings.Contains(q, bad)) {
			refuse()
			return
		}
		node := m{"id": id}
		for _, k := range []string{"name", "site", "room", "lensTags", "containers"} {
			if strings.Contains(q, k) {
				node[k] = "by id"
			}
		}
		answer(m{"device": node})
		return
	}
	for _, field := range lensFields {
		if strings.Contains(q, field+"(") {
			record(field)
			if deny(field) {
				return
			}
			if field == "deviceSearch" && len(f.pages[field]) > 0 && strings.Contains(q, "containers") {
				js, _ := json.Marshal(f.pages[field][0])
				for id := range f.badDevices { // one unreadable device refuses the whole page, unless only ids are asked
					if strings.Contains(string(js), `"`+id+`"`) {
						refuse()
						return
					}
				}
			}
			if len(f.pages[field]) == 0 {
				http.Error(w, "no page queued for "+field, 500)
				return
			}
			page := f.pages[field][0]
			f.pages[field] = f.pages[field][1:]
			if field == "deviceSearch" || field == "groups" || field == "getAllResourceFiles" {
				answer(m{field: page})
			} else {
				answer(m{"tenant": m{field: page}})
			}
			return
		}
	}
	switch {
	case strings.Contains(q, "calculateQueryCost"):
		record("calculateQueryCost")
		answer(m{"calculateQueryCost": m{"queryCost": 3, "costUsed": 99990, "costRemaining": 10, "secondsToReset": 17}})
	case strings.Contains(q, "userGroupsForTenant("):
		record("userGroupsForTenant")
		answer(m{"userGroupsForTenant": f.userGroups})
	case strings.Contains(q, "getPolicies"):
		record("getPolicies")
		if deny(fmt.Sprint(v["scope"])) {
			return
		}
		p, ok := f.policies[fmt.Sprint(v["scope"])]
		if !ok {
			p = []any{}
		}
		answer(m{"getPolicies": p})
	default:
		record("tenant")
		answer(m{"tenant": f.tenant})
	}
}

func (f *fakeLens) sent(field string) []m {
	var out []m
	for _, c := range f.calls {
		if c.field == field {
			out = append(out, c.vars)
		}
	}
	return out
}

func conn(nodes []any, cursor any, more bool, extra ...any) m {
	edges := []any{}
	for _, n := range nodes {
		edges = append(edges, m{"node": n})
	}
	c := m{"pageInfo": m{"hasNextPage": more, "endCursor": cursor}, "edges": edges}
	for i := 0; i < len(extra); i += 2 {
		c[extra[i].(string)] = extra[i+1]
	}
	return c
}

func ids(key string, vals ...string) []any {
	var out []any
	for _, v := range vals {
		out = append(out, m{key: v})
	}
	return out
}

func devPage(devs []string, tok any, more bool, total any, errField any) m {
	edges := []any{}
	for _, i := range devs {
		edges = append(edges, m{"node": m{"id": i, "name": i, "site": nil, "room": nil, "lensTags": []any{}, "containers": []any{}}})
	}
	return m{"error": errField, "pageInfo": m{"hasNextPage": more, "nextToken": tok, "totalCount": total}, "edges": edges}
}

func defaultTenant() m {
	return m{"id": "t", "name": "T", "deviceCount": 2, "region": m{"id": "EU-1"}}
}

// lens is a fakeLens with one page per connection unless the test supplies its own.
func lens(over map[string][]any) *fakeLens {
	f := &fakeLens{tenant: defaultTenant(), policies: map[string]any{}, userGroups: []any{}, pages: map[string][]any{
		"sites":               {conn(ids("id", "s1"), nil, false)},
		"roomData":            {conn(ids("id", "r1"), nil, false)},
		"lensTagsPaginated":   {conn(ids("id", "g1"), nil, false)},
		"deviceSearch":        {devPage([]string{"dev-1", "dev-2"}, nil, false, 2, nil)},
		"groups":              {conn(nil, nil, false, "total", 0)},
		"getAllResourceFiles": {conn(nil, nil, false, "total", 0)},
	}}
	for k, v := range over {
		f.pages[k] = v
	}
	return f
}

type progressCall struct {
	stage string
	done  int
	total any
}

func runLens(t *testing.T, f *fakeLens, allowMismatch bool) (*Snapshot, []progressCall, error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := NewClient(testCfg)
	c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
	var seen []progressCall
	s, err := c.FetchAll(func(stage string, done int, total any) { seen = append(seen, progressCall{stage, done, total}) }, allowMismatch)
	return s, seen, err
}

func mustRun(t *testing.T, f *fakeLens) *Snapshot {
	t.Helper()
	s, _, err := runLens(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func failRun(t *testing.T, f *fakeLens, wantIn string) string {
	t.Helper()
	_, _, err := runLens(t, f, false)
	if err == nil {
		t.Fatal("no error")
	}
	msg := apiErr(t, err)
	if !strings.Contains(msg, wantIn) {
		t.Fatalf("%q does not contain %q", msg, wantIn)
	}
	return msg
}

// column returns field k of every row in a table, as text.
func column(t *testing.T, table any, k string) []string {
	t.Helper()
	out := []string{}
	for _, r := range table.([]any) {
		v, _ := r.(Obj).Get(k)
		out = append(out, fmt.Sprint(v))
	}
	return out
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func completeMap(o Obj) map[string]bool {
	out := map[string]bool{}
	for _, f := range o {
		out[f.Key] = f.Val.(bool)
	}
	return out
}

func TestFetchAllFollowsEveryPage(t *testing.T) {
	f := lens(map[string][]any{"sites": {conn(ids("id", "s1", "s2"), "c2", true), conn(ids("id", "s3"), nil, false)}})
	s := mustRun(t, f)
	eq(t, column(t, s.Tables["sites"], "id"), []string{"s1", "s2", "s3"})
	eq(t, fmt.Sprint(f.sent("sites")[0]["cursor"], " ", f.sent("sites")[1]["cursor"]), "0 c2")
}

func TestFetchAllAbortsWhenHasNextPageButCursorIsNull(t *testing.T) {
	f := lens(map[string][]any{"sites": {conn(ids("id", "s1"), nil, true), conn(ids("id", "never"), nil, false)}})
	failRun(t, f, "hasNextPage")
	eq(t, len(f.sent("sites")), 1)
}

func TestFetchAllAbortsWhenDeviceHasNextPageButTokenIsNull(t *testing.T) {
	f := lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1"}, nil, true, 2, nil), devPage([]string{"dev-2"}, nil, false, 2, nil)}})
	failRun(t, f, "hasNextPage")
	eq(t, len(f.sent("deviceSearch")), 1)
}

func TestDeviceErrorFieldFailsThePage(t *testing.T) {
	for errField, want := range map[string]string{
		"partial": "fetch failed: devices: deviceSearch returned an error field (partial)",
		"":        "fetch failed: devices: deviceSearch returned an error field (empty string)",
	} {
		msg := failRun(t, lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1", "dev-2"}, nil, false, 2, errField)}}), "error field")
		eq(t, msg, want)
	}
	msg := failRun(t, lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1"}, nil, false, 2, "gateway saw Authorization: Bearer tok")}}), "Bearer ***")
	if strings.Contains(msg, "Bearer tok") {
		t.Fatal(msg)
	}
}

func info(cursor any) Obj { return Obj{{"hasNextPage", true}, {"endCursor", cursor}} }

func TestNextAcceptsAnIntegerZeroCursorButNotNullOrEmpty(t *testing.T) {
	c, done, err := next(info(json.Number("0")), "endCursor", map[string]bool{}, "x")
	if err != nil || done || c != json.Number("0") {
		t.Fatal(c, done, err)
	}
	for _, bad := range []any{nil, ""} {
		if _, _, err := next(info(bad), "endCursor", map[string]bool{}, "x"); !strings.Contains(apiErr(t, err), "hasNextPage") {
			t.Error(err)
		}
	}
	if _, done, err := next(Obj{{"hasNextPage", false}}, "endCursor", map[string]bool{}, "x"); !done || err != nil {
		t.Fatal(done, err)
	}
}

func TestNextKeepsIntegerZeroAndStringZeroApart(t *testing.T) {
	seen := map[string]bool{}
	if _, _, err := next(info("0"), "endCursor", seen, "x"); err != nil {
		t.Fatal(err)
	}
	if c, _, err := next(info(json.Number("0")), "endCursor", seen, "x"); err != nil || c != json.Number("0") {
		t.Fatal(c, err)
	}
}

func TestNextRejectsACursorThatIsNotAStringOrInteger(t *testing.T) {
	for _, bad := range []any{Obj{{"a", json.Number("1")}}, []any{"a"}, json.Number("1.5"), true} {
		_, _, err := next(info(bad), "endCursor", map[string]bool{}, "x")
		if !strings.Contains(apiErr(t, err), "not a string or integer") {
			t.Error(bad, err)
		}
	}
}

func TestFetchAllAbortsWhenTheServerRepeatsACursor(t *testing.T) {
	f := lens(map[string][]any{"sites": {conn(ids("id", "s1"), "c2", true), conn(ids("id", "s2"), "c2", true)}})
	failRun(t, f, "did not advance")
	eq(t, len(f.sent("sites")), 2)
	f = lens(map[string][]any{"deviceSearch": {devPage([]string{"a"}, "n2", true, 2, nil), devPage([]string{"b"}, "n2", true, 2, nil)}})
	failRun(t, f, "did not advance")
	eq(t, len(f.sent("deviceSearch")), 2)
}

func TestFetchAllAbortsOnAnAlternatingCursor(t *testing.T) {
	var sites, devs []any
	for _, c := range "ABABABAB" {
		sites = append(sites, conn(ids("id", "s"), string(c), true))
		devs = append(devs, devPage([]string{"d"}, string(c), true, 2, nil))
	}
	f := lens(map[string][]any{"sites": sites})
	failRun(t, f, "did not advance")
	eq(t, len(f.sent("sites")), 3)
	f = lens(map[string][]any{"deviceSearch": devs})
	failRun(t, f, "did not advance")
	eq(t, len(f.sent("deviceSearch")), 3)
}

func TestFetchAllAbortsCleanlyOnAnObjectCursorFromTheServer(t *testing.T) {
	failRun(t, lens(map[string][]any{"sites": {conn(ids("id", "s1"), m{"a": 1}, true)}}), "fetch failed: ")
	failRun(t, lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1"}, m{"a": 1}, true, 2, nil)}}), "fetch failed: ")
}

func TestANullTotalOnALaterCursorPageKeepsTheProgressTotal(t *testing.T) {
	f := lens(map[string][]any{"roomData": {conn(ids("id", "r1"), "c2", true, "total", 5), conn(ids("id", "r2"), "c3", true, "total", nil), conn(ids("id", "r3"), nil, false)}})
	_, seen, err := runLens(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	var totals []string
	for _, p := range seen {
		if p.stage == "rooms" {
			totals = append(totals, fmt.Sprint(p.total))
		}
	}
	eq(t, totals, []string{"<nil>", "5", "5"})
}

func TestAResponseContainerOfTheWrongShapeIsAnApiErrorNotAPanic(t *testing.T) {
	badPage := conn(ids("id", "s1"), nil, false)
	badPage["pageInfo"] = []any{}
	badDev := devPage([]string{"dev-1"}, nil, false, 2, nil)
	badDev["pageInfo"] = []any{}
	cases := map[string]*fakeLens{
		"connection":      lens(map[string][]any{"sites": {[]any{}}}),
		"pageInfo":        lens(map[string][]any{"sites": {badPage}}),
		"deviceSearch":    lens(map[string][]any{"deviceSearch": {[]any{}}}),
		"device pageInfo": lens(map[string][]any{"deviceSearch": {badDev}}),
		"edges":           lens(map[string][]any{"sites": {m{"pageInfo": m{"hasNextPage": false}, "edges": []any{1}}}}),
	}
	cases["tenant"] = lens(nil)
	cases["tenant"].tenant = []any{}
	cases["policies"] = lens(nil)
	cases["policies"].policies = map[string]any{"DEVICE": m{"a": 1}}
	cases["policy row"] = lens(nil)
	cases["policy row"].policies = map[string]any{"DEVICE": []any{"not-an-object"}}
	for name, f := range cases {
		_, _, err := runLens(t, f, false)
		if err == nil || !strings.HasPrefix(apiErr(t, err), "fetch failed: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	row := lens(nil)
	row.policies = map[string]any{"DEVICE": []any{"not-an-object"}}
	msg := failRun(t, row, "")
	eq(t, msg, "fetch failed: policies (DEVICE): getPolicies returned a non-object row")
}

func TestANullTotalCountOnALaterPageDoesNotEraseAnEarlierOne(t *testing.T) {
	s := mustRun(t, lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1"}, "n2", true, 2, nil), devPage([]string{"dev-2"}, nil, false, nil, nil)}}))
	eq(t, len(s.Tables["devices"].([]any)), 2)
}

func TestFetchAllPagesDevicesByNextToken(t *testing.T) {
	f := lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1"}, "n2", true, 2, nil), devPage([]string{"dev-2"}, nil, false, 2, nil)}})
	s := mustRun(t, f)
	eq(t, column(t, s.Tables["devices"], "id"), []string{"dev-1", "dev-2"})
	sent := f.sent("deviceSearch")
	eq(t, fmt.Sprint(sent[0]["tok"], " ", sent[1]["tok"]), "<nil> n2")
	// the tenant's own region goes to every device page: deviceSearch defaults to US-1
	eq(t, fmt.Sprint(sent[0]["region"], " ", sent[1]["region"]), "EU-1 EU-1")
}

func TestFetchAllUnwrapsNodesForEveryConnection(t *testing.T) {
	s := mustRun(t, lens(nil))
	eq(t, string(EncodePython([]any{s.Tables["sites"], s.Tables["rooms"], s.Tables["tags"]})),
		string(EncodePython([]any{[]any{Obj{{"id", "s1"}}}, []any{Obj{{"id", "r1"}}}, []any{Obj{{"id", "g1"}}}})))
	eq(t, column(t, s.Tables["devices"], "id"), []string{"dev-1", "dev-2"})
}

func TestDeviceCountMismatch(t *testing.T) {
	f := lens(nil)
	f.tenant.(m)["deviceCount"] = 5
	msg := failRun(t, f, "tenant reports 5 devices but deviceSearch reports 2; check that the credentials cover the whole tenant")
	_ = msg
	f = lens(nil)
	f.tenant.(m)["deviceCount"] = 5
	s, _, err := runLens(t, f, true)
	if err != nil || completeMap(s.Complete)["devices"] {
		t.Fatal(err)
	}
	f = lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1", "dev-2"}, nil, false, nil, nil)}})
	failRun(t, f, "deviceSearch reports None")
	// Two missing counts agree on nothing: the server reported no total, so nothing is proven.
	f = lens(map[string][]any{"deviceSearch": {devPage([]string{"dev-1", "dev-2"}, nil, false, nil, nil)}})
	f.tenant.(m)["deviceCount"] = nil
	failRun(t, f, "tenant reports None devices but deviceSearch reports None")
}

func TestFetchAllRefusesATenantWithoutARegion(t *testing.T) {
	for _, region := range []any{nil, m{}, m{"id": ""}, m{"id": nil}, "EU-1"} {
		f := lens(nil)
		f.tenant.(m)["region"] = region
		failRun(t, f, "region")
	}
}

func TestFetchAllMarksPoliciesIncompleteAndEverythingElseComplete(t *testing.T) {
	s := mustRun(t, lens(nil))
	eq(t, completeMap(s.Complete), map[string]bool{"sites": true, "rooms": true, "tags": true, "devices": true,
		"policies": false, "device_groups": true, "user_groups": false, "resource_files": true})
	var keys []string
	for _, f := range s.Complete {
		keys = append(keys, f.Key)
	}
	eq(t, keys, Stages)
}

func TestFetchAllAsksGetPoliciesOncePerScopeAndJoinsTheAnswers(t *testing.T) {
	f := lens(nil)
	f.policies = map[string]any{"DEVICE": ids("policyId", "p1"), "FAMILY_MODEL": ids("policyId", "p2", "p1"),
		"GLOBAL": []any{m{"policyId": nil, "name": "a"}, m{"policyId": nil, "name": "b"}}}
	s := mustRun(t, f)
	var scopes []string
	for _, v := range f.sent("getPolicies") {
		scopes = append(scopes, fmt.Sprint(v["scope"]))
		eq(t, v["tid"], "t")
	}
	eq(t, scopes, PolicyScopes)
	// a repeat across scopes is kept once; null ids are never merged
	eq(t, column(t, s.Tables["policies"], "policyId"), []string{"p1", "<nil>", "<nil>", "p2"})
}

func TestFetchAllPagesDeviceGroupsAndReadsUserGroups(t *testing.T) {
	f := lens(map[string][]any{
		"groups": {conn(ids("id", "g1"), "c2", true, "total", 2), conn(ids("id", "g2"), nil, false, "total", 2)},
	})
	f.userGroups = []any{m{"id": "ug1", "name": "Admins"}}
	s := mustRun(t, f)
	eq(t, column(t, s.Tables["device_groups"], "id"), []string{"g1", "g2"})
	eq(t, column(t, s.Tables["user_groups"], "name"), []string{"Admins"})
	eq(t, fmt.Sprint(f.sent("groups")[0]["cursor"], " ", f.sent("groups")[1]["cursor"]), "<nil> c2")
}

// Users are personal data: no request may ask for them, for a device's user, for who uploaded a file, or even
// how many there are. (User groups are not users: userGroupsForTenant is asked for the groups and their policies.)
func TestNoRequestAsksForUsers(t *testing.T) {
	f := lens(nil)
	mustRun(t, f)
	if len(f.queries) < len(Stages) {
		t.Fatal(f.queries)
	}
	for _, q := range f.queries {
		if m := regexp.MustCompile(`(?i)\busers?\b|user_?id|user_?name|email|uploadedBy|member`).FindString(strings.ReplaceAll(q, "groupMembership", "")); m != "" {
			t.Errorf("query asks for %q:\n%s", m, q)
		}
	}
}

func TestUserGroupsOfTheWrongShapeAreAnApiError(t *testing.T) {
	f := lens(nil)
	f.userGroups = m{"id": "x"}
	failRun(t, f, "fetch failed: ")
}

func TestFetchAllReportsProgressPerStage(t *testing.T) {
	_, seen, err := runLens(t, lens(nil), false)
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	for _, p := range seen {
		if len(stages) == 0 || stages[len(stages)-1] != p.stage {
			stages = append(stages, p.stage)
		}
	}
	eq(t, stages, append([]string{"tenant"}, Stages...))
}

func TestFetchAllRejectsAMissingTenant(t *testing.T) {
	f := lens(nil)
	f.nullTenant = true
	failRun(t, f, "null tenant")
}

func TestFetchAllExchangesATokenFirstAndSendsIt(t *testing.T) {
	f := lens(nil)
	mustRun(t, f)
	eq(t, f.calls[0].field, "token")
	eq(t, f.calls[1].auth, "Bearer tok")
}

func TestTheFixtureLoadsAndMatchesTheSpec(t *testing.T) {
	s := loadFixture(t)
	n := func(k string) int { return len(s.Tables[k].([]any)) }
	dc, _ := s.Tenant.Get("deviceCount")
	eq(t, string(dc.(json.Number)), fmt.Sprint(n("devices")))
	eq(t, []int{n("sites"), n("rooms"), n("tags"), n("policies"), n("device_groups"), n("user_groups")}, []int{2, 3, 2, 3, 1, 1})
	c := completeMap(s.Complete)
	eq(t, []bool{c["policies"], c["device_groups"], c["user_groups"]}, []bool{false, true, false})
	got := column(t, s.Tables["policies"], "policyId")
	eq(t, got, []string{"pol-1", "pol-site", "pol-group"})
}

// What each query must select for the server to answer correctly.
func TestQueriesSelectWhatTheServerNeeds(t *testing.T) {
	has := func(q, sub string) {
		t.Helper()
		if !strings.Contains(q, sub) {
			t.Errorf("query lacks %q:\n%s", sub, q)
		}
	}
	not := func(q, sub string) {
		t.Helper()
		if strings.Contains(q, sub) {
			t.Errorf("query must not contain %q:\n%s", sub, q)
		}
	}
	for _, q := range []string{QTenant, QSites, QRooms, QTags, QDevices, QPolicies, QDeviceGroups, QUserGroups, QResourceFiles} {
		if err := CheckReadOnly(q); err != nil {
			t.Error(err)
		}
	}
	// page sizes: roomData, lensTagsPaginated and deviceSearch default to 10, and a forgotten size looks like success
	has(QSites, "first: 100")
	has(QRooms, "limit: 100")
	has(QTags, "limit: 100")
	has(QDevices, "pageSize: 100")
	has(QDeviceGroups, "limit: 100")
	has(QDevices, "groupMembership")
	has(QResourceFiles, "first: 100")
	has(QResourceFiles, "after: $after")
	has(QPolicies, "configurationAttributes { name currentValue paramArray { currentValue } param2DArray { currentValue } }")
	has(QPolicies, "groupId")
	has(QDevices, "deviceSearch")
	not(QDevices, "searchDevices")
	has(QDevices, "region: $region") // without it an EU-1 tenant reads 0 devices with no error
	has(QTenant, "region { id }")
	has(QTenant, "$tid: ID!")
	has(QPolicies, "$tid: String!")
	has(QPolicies, "$scope: PolicyDeploymentScope!")
	not(QPolicies, "$tid: ID!")
	for _, q := range []string{QRooms, QTags} {
		has(q, "$cursor: Cursor)")
		not(q, "$cursor: String")
	}
	has(QSites, `$cursor: Cursor! = "0"`)
	not(QSites, "$cursor: String")
	has(QPolicies, "policyId")
	has(QPolicies, "deviceModel")
	has(QPolicies, "policyFamilyId")
	has(QDevices, "hardwareFamily")
	has(QDevices, "hardwareModel")
	has(QDevices, "model { hardwareFamily { policyFamilyId } }")
	not(QDevices, "contains")
	eq(t, strings.Join(PolicyScopes, ","), "DEVICE,DEVICE_MODEL,GLOBAL,SITE,FAMILY_SITE,GROUP,FAMILY_GROUP,FAMILY_MODEL,EXTERNAL_DEVICE")
}

// getAllResourceFiles pages by offset (after = rows so far, checked live 2026-12-04) and reports a total.
func TestResourceFilesArePagedByOffsetAndCheckedAgainstTheTotal(t *testing.T) {
	f := lens(map[string][]any{"getAllResourceFiles": {
		conn(ids("fileName", "a.png", "b.png"), nil, true, "total", 3),
		conn(ids("fileName", "c.xml"), nil, false, "total", 3)}})
	s, _, err := runLens(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, len(s.Tables["resource_files"].([]any)), 3)
	var after []string
	for _, v := range f.sent("getAllResourceFiles") {
		after = append(after, fmt.Sprint(v["after"]))
	}
	eq(t, after, []string{"0", "2"})
	c, _ := s.Complete.Get("resource_files")
	eq(t, c, true)

	short := lens(map[string][]any{"getAllResourceFiles": {conn(ids("fileName", "a.png"), nil, false, "total", 2)}})
	s, _, err = runLens(t, short, false)
	if err != nil {
		t.Fatal(err)
	}
	c, _ = s.Complete.Get("resource_files")
	eq(t, c, false)

	stuck := lens(map[string][]any{"getAllResourceFiles": {conn(nil, nil, true, "total", 2)}})
	if _, _, err = runLens(t, stuck, false); err == nil || !strings.Contains(err.Error(), "resource_files") {
		t.Fatal("an empty page that claims more was accepted:", err)
	}
}

// Policy settings can hold passwords and keys, and a snapshot is exported to other people: a setting keeps its
// name, and a value only as the resource file name it refers to (never a URL with its query, never anything else).
func TestPolicySettingsKeepOnlyTheFileNamesTheyUse(t *testing.T) {
	f := lens(map[string][]any{"getAllResourceFiles": {conn(ids("fileName", "a.png"), nil, false, "total", 1)}})
	f.policies["DEVICE"] = []any{m{"policyId": "p1", "name": "P", "policyDeploymentScope": "DEVICE", "deviceId": "dev-1",
		"configurationAttributes": []any{
			m{"name": "reg.1.auth.password", "currentValue": "hunter2", "paramArray": nil, "param2DArray": nil},
			m{"name": "device.background.image", "currentValue": "https://files.example/t/a.png?sig=abc"},
			m{"name": "list", "currentValue": nil, "paramArray": []any{m{"currentValue": "psk-secret"}, m{"currentValue": "a.png"}}}}}}
	s := mustRun(t, f)
	js := string(s.JSON())
	for _, leak := range []string{"hunter2", "sig=abc", "files.example", "psk-secret"} {
		if strings.Contains(js, leak) {
			t.Error("snapshot holds", leak)
		}
	}
	if !strings.Contains(js, "reg.1.auth.password") {
		t.Error("setting names are dropped")
	}
	// A dropped value leaves no field behind: no null, no empty list.
	for _, empty := range []string{`"currentValue": null`, `"paramArray": null`, `"param2DArray": null`, `"paramArray": []`} {
		if strings.Contains(js, empty) {
			t.Error("snapshot holds", empty)
		}
	}
	if strings.Count(js, `"currentValue": "a.png"`) != 2 { // the background setting and the list item
		t.Error("a value naming a file was dropped:\n", js)
	}
	g := mustGraph(t, s)
	eq(t, dsts(g.Deps["Policy:p1"])["ResourceFile:a.png"], "device.background.image")
}

// An API client may lack a permission: the error says which stage (and policy scope) was refused.
func TestARefusedStageIsNamed(t *testing.T) {
	for denied, want := range map[string]string{
		"GLOBAL":              "fetch failed: policies (GLOBAL): Authorization failed",
		"groups":              "fetch failed: device_groups: Authorization failed",
		"deviceSearch":        "fetch failed: devices: Authorization failed",
		"getAllResourceFiles": "fetch failed: resource_files: Authorization failed",
		"sites":               "fetch failed: sites: Authorization failed",
	} {
		f := lens(nil)
		f.denied = map[string]bool{denied: true}
		failRun(t, f, want)
	}
}

// A failed fetch leaves a log of every request that is safe to send: what was asked, when, what came back and
// what the API said about its cost, never a credential, token, tenant id or record.
func TestTheRequestLogSaysWhatHappenedAndNothingSecret(t *testing.T) {
	f := lens(nil)
	f.denied = map[string]bool{"groups": true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ratelimit-remaining", "12")
		w.Header().Set("x-ratelimit-other", "5")
		w.Header().Set("Via", "1.1 inspector")
		f.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := testCfg
	cfg.TenantID = "tenant-0123456789"
	c := NewClient(cfg)
	c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
	if _, err := c.FetchAll(nil, false); err == nil {
		t.Fatal("no error")
	}
	log := strings.Join(c.Log, "\n")
	for _, want := range []string{"lens-dump ", "insecure=false", "token: HTTP 200", "devices 0/? (pageSize: 100): HTTP 200", "policies 2/9",
		"device_groups 0/? (limit: 100): HTTP 200", "Authorization failed", "ratelimit-remaining=12", "ratelimit-reset=missing",
		"x-ratelimit-other=5", "via=1.1 inspector", "cost check: HTTP 200", `"costRemaining":10`, "pageSize: 100"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q", want)
		}
	}
	for _, bad := range []string{cfg.ClientSecret, cfg.ClientID, "Bearer", cfg.TenantID, "dev-1", "s1"} {
		if strings.Contains(log, bad) {
			t.Errorf("log holds %q", bad)
		}
	}
}

// One device the API client may not read refuses its whole page (seen live 2026-12-18 on the last page of 42):
// the page's devices are then read one by one. The refused device, or its refused field, is left out and named,
// and Devices are marked incomplete.
func TestADevicePageRefusedForOneDeviceIsReadDeviceByDevice(t *testing.T) {
	noSleep(t)
	for bad, wantLog := range map[string]string{"": "device dev-2: not readable", "containers": "device dev-2: refused: containers { id }"} {
		f := lens(nil)
		f.badDevices = map[string]string{"dev-2": bad}
		srv := httptest.NewServer(f)
		t.Cleanup(srv.Close)
		c := NewClient(testCfg)
		c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
		var said []string
		c.OnWait = func(_ time.Duration, why string) { said = append(said, why) }
		s, err := c.FetchAll(nil, false)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"dev-1", "dev-2"}
		if bad == "" {
			want = []string{"dev-1"}
		}
		eq(t, column(t, s.Tables["devices"], "id"), want)
		eq(t, completeMap(s.Complete)["devices"], false)
		if log := strings.Join(c.Log, "\n"); !strings.Contains(log, wantLog) {
			t.Errorf("log lacks %q:\n%s", wantLog, log)
		}
		if all := strings.Join(said, "\n"); !strings.Contains(all, "dev-2") {
			t.Errorf("the console does not name the device: %q", all)
		}
		if bad != "" {
			row := s.Tables["devices"].([]any)[1].(Obj)
			if _, has := row.Get("containers"); has {
				t.Error("the refused field was kept")
			}
			if _, has := row.Get("site"); !has {
				t.Error("a readable field was dropped")
			}
		}
	}
}

// A deviceSearch token only works with the page size it came from: with another it answers an empty last page,
// without an error (seen live 2026-12-18). When a page costs too much and is halved, the devices start over.
func TestHalvingThePageSizeStartsTheDevicesOver(t *testing.T) {
	noSleep(t)
	c, _ := fakeServer(t, func(w http.ResponseWriter, _ *http.Request, body string) {
		var b struct{ Variables m }
		json.Unmarshal([]byte(body), &b)
		tok, size := b.Variables["tok"], regexp.MustCompile(`pageSize: (\d+)`).FindStringSubmatch(body)[1]
		page := func(p m) { json.NewEncoder(w).Encode(m{"data": m{"deviceSearch": p}}) }
		switch {
		case size == "100" && tok == nil:
			page(devPage([]string{"d1"}, "T100", true, 2, nil))
		case size == "100":
			w.WriteHeader(400)
			io.WriteString(w, costRefusal)
		case size == "50" && tok == nil:
			page(devPage([]string{"d1"}, "T50", true, 2, nil))
		case size == "50" && tok == "T50":
			page(devPage([]string{"d2"}, nil, false, 2, nil))
		default: // a token with another page size
			page(devPage(nil, nil, false, 0, nil))
		}
	})
	devs, total, err := c.devicePages("tok", func(string, int, any) {}, "EU-1")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, column(t, devs, "id"), []string{"d1", "d2"})
	eq(t, pyStr(total), "2")
}

// Several refused devices on one page, on two pages: each is found by itself, all the others are kept.
func TestSeveralRefusedDevicesAcrossPagesAreEachFound(t *testing.T) {
	noSleep(t)
	f := lens(map[string][]any{"deviceSearch": {
		devPage([]string{"a1", "a2", "a3", "a4", "a5"}, "T", true, 8, nil),
		devPage([]string{"b1", "b2", "b3"}, nil, false, 8, nil)}})
	f.tenant.(m)["deviceCount"] = 8
	f.badDevices = map[string]string{"a2": "", "a4": "containers", "b3": ""}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := NewClient(testCfg)
	c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
	s, err := c.FetchAll(nil, false)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, column(t, s.Tables["devices"], "id"), []string{"a1", "a3", "a4", "a5", "b1", "b2"})
	eq(t, len(c.Refused), 3)
	for i, want := range []string{"device a2: not readable", "device a4: refused: containers { id }", "device b3: not readable"} {
		if !strings.Contains(c.Refused[i], want) {
			t.Errorf("%q lacks %q", c.Refused[i], want)
		}
	}
}
