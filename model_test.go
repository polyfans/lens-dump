package main

import (
	"errors"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func mustGraph(t *testing.T, s *Snapshot) *Graph {
	t.Helper()
	g, err := BuildGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func fixtureGraph(t *testing.T) *Graph { return mustGraph(t, loadFixture(t)) }

func jsonRows(t *testing.T, js string) []any {
	t.Helper()
	v, err := Decode([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return v.([]any)
}

// edited is the fixture with table replaced (set) or extended (add) by the JSON rows given.
func edited(t *testing.T, edits ...string) *Snapshot {
	t.Helper()
	s := loadFixture(t)
	for i := 0; i < len(edits); i += 3 {
		op, table, js := edits[i], edits[i+1], edits[i+2]
		if op == "add" {
			s.Tables[table] = append(s.Tables[table].([]any), jsonRows(t, js)...)
		} else {
			s.Tables[table] = jsonRows(t, js)
		}
	}
	return s
}

func setComplete(s *Snapshot, kv map[string]any) {
	var out Obj
	for _, f := range s.Complete {
		if v, ok := kv[f.Key]; ok {
			if v == "<drop>" {
				continue
			}
			f.Val = v
		}
		out = append(out, f)
	}
	for k, v := range kv {
		if _, ok := s.Complete.Get(k); !ok {
			out = append(out, Field{k, v})
		}
	}
	s.Complete = out
}

func edgeCount(g *Graph, index map[string][]Edge, onlyLoaded bool) map[Edge]int {
	out := map[Edge]int{}
	for _, es := range index {
		for _, e := range es {
			if !onlyLoaded || g.Records[e.Dst] != nil {
				out[e]++
			}
		}
	}
	return out
}

func edgeSet(g *Graph) map[Edge]bool {
	out := map[Edge]bool{}
	for e := range edgeCount(g, g.Deps, false) {
		out[e] = true
	}
	return out
}

func byKey(rs []Reached) map[string]Reached {
	out := map[string]Reached{}
	for _, r := range rs {
		out[r.Key] = r
	}
	return out
}

func keysOf(rs []Reached) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Key)
	}
	return out
}

var json1 = jsonNumber1()

func routes(r Reached) string { return strings.Join(r.Routes, ",") }

func TestBuildGraphLoadsEveryRecordKeyedByTypeAndID(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, Key("Device", "dev-1"), "Device:dev-1")
	if g.Records["Device:dev-1"] == nil || g.Records["Policy:pol-1"].Type != "Policy" || g.Records["Site:site-a"] == nil {
		t.Fatal("records missing")
	}
	eq(t, g.Records["Policy:pol-1"].ID, "pol-1") // policyId, not id
	u := g.Records["User:user-1"]
	eq(t, []string{u.ID, u.Name}, []string{"user-1", "Ada"})
}

func TestCountsReportsOneEntryPerType(t *testing.T) {
	eq(t, fixtureGraph(t).Counts(), map[string]int{"Site": 2, "Room": 3, "Tag": 2, "Device": 7, "Policy": 4, // 3 + the user group's
		"DeviceGroup": 1, "User": 1, "UserGroup": 1, "ResourceFile": 1})
}

func TestGraphCarriesTheTenantItWasBuiltFrom(t *testing.T) {
	s := loadFixture(t)
	g := mustGraph(t, s)
	name, _ := g.Tenant.Get("name")
	eq(t, name, "Fixture Tenant")
	g.Tenant[0].Val = "changed"
	if id, _ := s.Tenant.Get("id"); id != "tenant-1" {
		t.Fatal("the graph's tenant is not a copy")
	}
}

func fields(es []Edge) map[string]bool {
	out := map[string]bool{}
	for _, e := range es {
		out[e.Field] = true
	}
	return out
}

func TestDeviceWithNoSiteAndNoRoomHasNoSuchEdges(t *testing.T) {
	g := fixtureGraph(t)
	f := fields(g.Deps["Device:dev-orphan"])
	if f["site"] || f["room"] {
		t.Fatal(f)
	}
	f = fields(g.Deps["Device:dev-1"])
	if !f["site"] || !f["room"] {
		t.Fatal(f)
	}
}

func TestSiteTagEdgeIsEmitted(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, g.Deps["Site:site-a"], []Edge{{"Site:site-a", "Tag:tag-mtr", "tags"}})
	eq(t, len(g.Deps["Site:site-b"]), 0)
}

func TestContainsIsNotASecondEdge(t *testing.T) {
	g := fixtureGraph(t)
	if _, ok := g.Records["Device:dev-parent"].Raw.Get("contains"); !ok {
		t.Fatal("fixture lost dev-parent.contains")
	}
	if edgeFields := fields(flatten(g.Deps)); edgeFields["contains"] {
		t.Fatal("contains made an edge")
	}
	eq(t, g.Deps["Device:dev-parent"], []Edge{{"Device:dev-parent", "Site:site-a", "site"}})
	if !edgeSet(g)[Edge{"Device:dev-child", "Device:dev-parent", "containers"}] {
		t.Fatal("containment edge missing")
	}
}

func flatten(index map[string][]Edge) []Edge {
	var out []Edge
	for _, es := range index {
		out = append(out, es...)
	}
	return out
}

func TestReverseIndexMirrorsEveryForwardEdge(t *testing.T) {
	g := fixtureGraph(t)
	fwd, rev := edgeCount(g, g.Deps, true), edgeCount(g, g.Rdeps, false)
	if len(fwd) == 0 {
		t.Fatal("no edges")
	}
	eq(t, fwd, rev)
	for k, es := range g.Rdeps {
		for _, e := range es {
			if e.Dst != k {
				t.Fatal(e, k)
			}
		}
	}
}

func TestGroupUserAndUserGroupEdges(t *testing.T) {
	g := fixtureGraph(t)
	es := edgeSet(g)
	for _, e := range []Edge{{"Device:dev-1", "DeviceGroup:group-1", "groupMembership"}, {"Device:dev-1", "User:user-1", "user"},
		{"User:user-1", "UserGroup:ugrp-1", "groups"}} {
		if !es[e] {
			t.Error("missing", e)
		}
	}
	got := keysOf(g.NeededBy("DeviceGroup:group-1"))
	sort.Strings(got)
	eq(t, got, []string{"Device:dev-1", "Policy:pol-1", "Policy:pol-group"})
	eq(t, g.Deps["Policy:pol-group"], []Edge{{"Policy:pol-group", "DeviceGroup:group-1", "groupId"}})
}

func TestAPolicyWithoutGroupIDMakesNoGroupEdge(t *testing.T) {
	s := loadFixture(t)
	for _, p := range s.Tables["policies"].([]any) {
		o := p.(Obj)
		for i, f := range o {
			if f.Key == "groupId" {
				o[i].Key = "notGroupId"
			}
		}
	}
	eq(t, len(mustGraph(t, s).Deps["Policy:pol-group"]), 0)
}

func TestCompleteFlags(t *testing.T) {
	g := fixtureGraph(t)
	if g.Complete["policies"] || !g.Complete["sites"] || len(g.Complete) != 9 {
		t.Fatal(g.Complete)
	}
	eq(t, g.IncompleteTypes(), map[string]bool{"Policy": true, "User": true, "UserGroup": true})
	all := map[string]any{}
	for _, st := range Stages {
		all[st] = false
	}
	s := loadFixture(t)
	setComplete(s, all)
	eq(t, len(mustGraph(t, s).IncompleteTypes()), 9)
	for _, pt := range PluralToType {
		flags := map[string]any{}
		for _, st := range Stages {
			flags[st] = st != pt[0]
		}
		s := loadFixture(t)
		setComplete(s, flags)
		eq(t, mustGraph(t, s).IncompleteTypes(), map[string]bool{pt[1]: true})
	}
}

func TestBadCompleteMapsFailAtConstruction(t *testing.T) {
	cases := map[string]map[string]any{
		`unknown \['groups'\]`:           {"groups": true},
		`missing \['policies'\]`:         {"policies": "<drop>"},
		`non-boolean .*'policies'`:       {"policies": "false"},
		`non-boolean .*'policies': 1`:    {"policies": json1},
		`non-boolean .*'policies': None`: {"policies": nil},
	}
	for re, kv := range cases {
		s := loadFixture(t)
		setComplete(s, kv)
		_, err := BuildGraph(s)
		if err == nil || !regexp.MustCompile(re).MatchString(err.Error()) {
			t.Errorf("%s: %v", re, err)
		}
	}
}

func TestDepsAndRdepsAreTotalOverRecords(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, len(g.Deps), len(g.Records))
	eq(t, len(g.Rdeps), len(g.Records))
	eq(t, len(g.Keys), len(g.Records))
	for _, k := range g.Keys {
		if _, ok := g.Deps[k]; !ok {
			t.Fatal(k)
		}
		if _, ok := g.Rdeps[k]; !ok {
			t.Fatal(k)
		}
	}
}

func TestEdgeToAbsentTargetIsRecorded(t *testing.T) {
	g := fixtureGraph(t)
	e := Edge{"Device:dev-dangling", "Site:site-missing", "site"}
	eq(t, g.Deps[e.Src], []Edge{e})
	if _, ok := g.Rdeps[e.Dst]; ok || g.Records[e.Dst] != nil {
		t.Fatal("dangling target got an entry")
	}
}

func TestFullEdgeSetMatchesTheFixture(t *testing.T) {
	want := map[Edge]bool{}
	for _, e := range [][3]string{
		{"Device:dev-1", "Site:site-a", "site"}, {"Device:dev-1", "Room:room-1", "room"},
		{"Device:dev-1", "Tag:tag-mtr", "lensTags"}, {"Device:dev-1", "Tag:tag-fin", "lensTags"},
		{"Device:dev-parent", "Site:site-a", "site"}, {"Device:dev-child", "Site:site-a", "site"},
		{"Device:dev-child", "Device:dev-parent", "containers"}, {"Device:dev-x", "Device:dev-y", "containers"},
		{"Device:dev-y", "Device:dev-x", "containers"}, {"Device:dev-dangling", "Site:site-missing", "site"},
		{"Room:room-1", "Site:site-a", "site"}, {"Room:room-1", "Tag:tag-mtr", "tags"},
		{"Room:room-unrelated", "Site:site-b", "site"}, {"Site:site-a", "Tag:tag-mtr", "tags"},
		{"Policy:pol-1", "Device:dev-1", "deviceId"}, {"Policy:pol-site", "Site:site-a", "siteId"},
		{"Policy:pol-group", "DeviceGroup:group-1", "groupId"}, {"Device:dev-1", "DeviceGroup:group-1", "groupMembership"},
		{"Device:dev-1", "User:user-1", "user"}, {"User:user-1", "UserGroup:ugrp-1", "groups"}, {"Policy:ugp-bt", "UserGroup:ugrp-1", "policies"},
	} {
		want[Edge{e[0], e[1], e[2]}] = true
	}
	eq(t, edgeSet(fixtureGraph(t)), want)
}

func TestMissingKeysNullsAndEmptyListsEmitNothing(t *testing.T) {
	g2 := mustGraph(t, edited(t,
		"add", "devices", `[{"id": "bare", "name": "bare"},
			{"id": "nulls", "name": "nulls", "site": null, "room": null, "lensTags": null, "containers": null, "groupMembership": null, "user": null},
			{"id": "empties", "name": "empties", "site": null, "room": null, "lensTags": [], "containers": [], "groupMembership": []},
			{"id": "positive", "name": "positive", "site": {"id": "site-a"}}]`,
		"add", "rooms", `[{"id": "bare-r", "name": "bare-r"}, {"id": "nulls-r", "name": "nulls-r", "site": null, "tags": null}]`,
		"add", "sites", `[{"id": "bare-s", "name": "bare-s"}, {"id": "nulls-s", "name": "nulls-s", "tags": null}, {"id": "empty-s", "name": "empty-s", "tags": []}]`,
		"add", "policies", `[{"policyId": "bare-p", "name": "bare-p"}, {"policyId": "nulls-p", "name": "nulls-p", "deviceId": null, "siteId": null, "groupId": ""}]`))
	for _, k := range []string{"Device:bare", "Device:nulls", "Device:empties", "Room:bare-r", "Room:nulls-r", "Site:bare-s",
		"Site:nulls-s", "Site:empty-s", "Policy:bare-p", "Policy:nulls-p"} {
		if g2.Records[k] == nil || len(g2.Deps[k]) != 0 {
			t.Error(k, g2.Deps[k])
		}
	}
	eq(t, g2.Deps["Device:positive"], []Edge{{"Device:positive", "Site:site-a", "site"}})
	eq(t, len(edgeSet(g2))-len(edgeSet(fixtureGraph(t))), 1)
}

func TestRepeatedTagGivesTwoEdgesAndTheReverseIndexAgrees(t *testing.T) {
	g2 := mustGraph(t, edited(t, "add", "devices", `[{"id": "twice", "name": "twice", "lensTags": [{"id": "tag-fin"}, {"id": "tag-fin"}]}]`))
	e := Edge{"Device:twice", "Tag:tag-fin", "lensTags"}
	eq(t, g2.Deps[e.Src], []Edge{e, e})
	eq(t, edgeCount(g2, g2.Rdeps, false)[e], 2)
	eq(t, edgeCount(g2, g2.Deps, true), edgeCount(g2, g2.Rdeps, false))
	// the walk still yields one row, one label
	rs := g2.Needs("Device:twice")
	eq(t, len(rs), 1)
	eq(t, routes(rs[0]), "lensTags")
}

func TestNullAndMissingPolicyIDsDoNotOverwriteEachOther(t *testing.T) {
	for _, js := range []string{`[{"policyId": null, "name": "first"}, {"policyId": null, "name": "second"}]`,
		`[{"name": "first"}, {"name": "second"}]`} {
		g2 := mustGraph(t, edited(t, "set", "policies", js))
		eq(t, g2.Counts()["Policy"], 3) // and the user group's
		eq(t, []string{g2.Records["Policy:<no id>"].Name, g2.Records["Policy:<no id>#2"].Name}, []string{"first", "second"})
	}
}

func TestGenuineDuplicateIDsBothSurvive(t *testing.T) {
	g2 := mustGraph(t, edited(t, "set", "devices", `[{"id": "dev-1", "name": "original"}, {"id": "dev-1", "name": "impostor"}]`))
	eq(t, g2.Counts()["Device"], 2)
	eq(t, g2.Records["Device:dev-1"].Name, "original") // the first keeps the plain key
	eq(t, g2.Records["Device:dev-1#2"].Name, "impostor")
	for k, r := range g2.Records {
		eq(t, Key(r.Type, r.ID), k)
	}
}

func TestNumericIDsUseTheirText(t *testing.T) {
	g2 := mustGraph(t, edited(t, "add", "sites", `[{"id": 42, "name": "numbered"}]`, "add", "devices", `[{"id": "n", "site": {"id": 42}}]`))
	eq(t, g2.Records["Site:42"].Name, "numbered")
	eq(t, g2.Records["Device:n"].Name, "n") // name falls back to the id
	eq(t, keysOf(g2.NeededBy("Site:42")), []string{"Device:n"})
}

func TestNeedsIsTransitiveAndRecordsTheHop(t *testing.T) {
	r := byKey(fixtureGraph(t).Needs("Device:dev-1"))
	eq(t, r["Room:room-1"].Hop, 1)
	eq(t, r["Site:site-a"].Hop, 1) // shortest wins: direct, not via room-1
	r2 := byKey(mustGraph(t, edited(t, "add", "devices", `[{"id": "chain", "name": "chain", "containers": [{"id": "dev-child"}]}]`)).Needs("Device:chain"))
	eq(t, []int{r2["Device:dev-child"].Hop, r2["Device:dev-parent"].Hop, r2["Site:site-a"].Hop}, []int{1, 2, 2})
}

func TestARecordReachedTwiceIsOneRowNamingBothRoutes(t *testing.T) {
	n := 0
	for _, x := range fixtureGraph(t).Needs("Device:dev-1") {
		if x.Key == "Site:site-a" {
			n++
			eq(t, routes(x), "site,via room")
		}
	}
	eq(t, n, 1)
}

func TestRoutesAreDeduplicated(t *testing.T) {
	r := byKey(fixtureGraph(t).Needs("Device:dev-1"))
	eq(t, routes(r["Tag:tag-fin"]), "lensTags")
	eq(t, routes(r["Tag:tag-mtr"]), "lensTags,via room,via site")
}

func TestNeedsNeverIncludesTheStartingRecord(t *testing.T) {
	g := fixtureGraph(t)
	for _, k := range []string{"Device:dev-1", "Device:dev-x"} {
		if _, ok := byKey(g.Needs(k))[k]; ok {
			t.Fatal(k)
		}
	}
	if _, ok := byKey(g.NeededBy("Device:dev-x"))["Device:dev-x"]; ok {
		t.Fatal("dev-x")
	}
}

func TestDanglingReferenceIsReturnedWithANilRecord(t *testing.T) {
	g := fixtureGraph(t)
	rs := g.Needs("Device:dev-dangling")
	eq(t, len(rs), 1)
	x := rs[0]
	if x.Key != "Site:site-missing" || x.Record != nil || x.Hop != 1 || routes(x) != "site" {
		t.Fatal(x)
	}
	if byKey(g.Needs("Device:dev-1"))["Room:room-1"].Record == nil {
		t.Fatal("resolved record missing")
	}
}

func TestWalksTerminateOnAContainmentCycle(t *testing.T) {
	g := fixtureGraph(t)
	for _, rs := range [][]Reached{g.Needs("Device:dev-x"), g.NeededBy("Device:dev-x")} {
		eq(t, len(rs), 1)
		eq(t, []any{rs[0].Key, rs[0].Hop}, []any{"Device:dev-y", 1})
	}
}

func TestNeededByWalksOnlyReverseEdgesSoASiteReachesNoTag(t *testing.T) {
	types := map[string]bool{}
	for _, x := range fixtureGraph(t).NeededBy("Site:site-a") {
		if x.Record != nil {
			types[x.Record.Type] = true
		}
	}
	eq(t, types, map[string]bool{"Room": true, "Device": true, "Policy": true})
}

func TestNeededByOfASiteReachesItsRoomsAndTheirDevices(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, routes(byKey(g.NeededBy("Device:dev-1"))["Policy:pol-1"]), "deviceId")
	out := byKey(g.NeededBy("Site:site-a"))
	eq(t, []int{out["Room:room-1"].Hop, out["Device:dev-1"].Hop, out["Device:dev-child"].Hop, out["Policy:pol-site"].Hop, out["Policy:pol-1"].Hop},
		[]int{1, 1, 1, 1, 2})
	eq(t, routes(out["Device:dev-1"]), "site,via room")
	eq(t, routes(out["Policy:pol-1"]), "via device")
	if _, ok := out["Device:dev-dangling"]; ok {
		t.Fatal("dev-dangling reached")
	}
}

func TestResultsAreSortedByHopThenTypeThenName(t *testing.T) {
	out := fixtureGraph(t).Needs("Device:dev-1")
	if len(out) < 2 {
		t.Fatal(out)
	}
	if !sort.SliceIsSorted(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Hop != b.Hop {
			return a.Hop < b.Hop
		}
		if a.Record.Type != b.Record.Type {
			return a.Record.Type < b.Record.Type
		}
		return a.Record.Name < b.Record.Name
	}) {
		t.Fatal(keysOf(out))
	}
	mixed := mustGraph(t, edited(t, "add", "devices", `[{"id": "mix", "name": "mix", "site": {"id": "site-missing"}, "room": {"id": "room-1"}}]`)).Needs("Device:mix")
	eq(t, []bool{mixed[0].Record == nil, mixed[1].Record == nil}, []bool{false, true}) // dangling sorts last within its hop
	eq(t, mixed[1].Hop, 1)
}

func TestARecordWithNoEdgesReturnsEmptyLists(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, len(g.Needs("Tag:tag-mtr")), 0)
	eq(t, len(g.NeededBy("Policy:pol-1")), 0)
}

func TestSyntheticIDsAreOpaqueToTheWalk(t *testing.T) {
	out := mustGraph(t, edited(t, "set", "policies", `[{"name": "anon", "deviceId": "dev-1"}]`)).NeededBy("Device:dev-1")
	eq(t, len(out), 1)
	eq(t, []string{out[0].Key, routes(out[0])}, []string{"Policy:<no id>", "deviceId"})
}

func TestACycleBackEdgeContributesNoLabel(t *testing.T) {
	out := mustGraph(t, edited(t, "add", "devices", `[{"id": "enter", "name": "enter", "containers": [{"id": "dev-x"}]}]`)).Needs("Device:enter")
	eq(t, len(out), 2)
	eq(t, []any{out[0].Key, out[0].Hop, routes(out[0])}, []any{"Device:dev-x", 1, "containers"})
	eq(t, []any{out[1].Key, out[1].Hop, routes(out[1])}, []any{"Device:dev-y", 2, "via device"})
}

// ---- model- and family-scoped policies (dev-1: hardwareModel "BT700", policy family "BT Adapter Group") ----

func policyGraph(t *testing.T, policies, extraDevices string) *Graph {
	t.Helper()
	if extraDevices == "" {
		extraDevices = "[]"
	}
	return mustGraph(t, edited(t, "set", "policies", policies, "add", "devices", extraDevices))
}

func dsts(es []Edge) map[string]string {
	out := map[string]string{}
	for _, e := range es {
		out[e.Dst] = e.Field
	}
	return out
}

// User group policies come only on the user group (live 2026-12-13: userGroupsForTenant.policies, type
// "user_group", no model field; getPolicies never returns them). Each is a Policy applying to its user group.
func TestAUserGroupsPoliciesArePolicyRecordsOnIt(t *testing.T) {
	g := fixtureGraph(t)
	p := g.Records["Policy:ugp-bt"]
	if p == nil || p.Name != "BT700 Device User Group(Admins) Update Policy" {
		t.Fatalf("%+v", p)
	}
	eq(t, g.Deps["Policy:ugp-bt"], []Edge{{"Policy:ugp-bt", "UserGroup:ugrp-1", "policies"}})
	eq(t, g.Counts()["Policy"], 4)
	if IsSynthetic(p) { // its own id is in "id", not "policyId": it can be ticked
		t.Fatal("a user group policy counted as synthesised")
	}
	// Its model is only in its name: the longest model of the tenant the name starts with.
	eq(t, g.PolicyModel(p), "BT700")
	g2 := policyGraph(t, `[{"policyId": "pm", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "BT7"}]`, "")
	eq(t, g2.PolicyModel(g2.Records["Policy:ugp-bt"]), "BT700")
	eq(t, g2.PolicyModel(&Record{"x", "Policy", "Headsets for Admins", Obj{{"name", "Headsets for Admins"}, {"type", "user_group"}}}), "")
}

func TestAModelPolicyLinksEveryDeviceOfThatModel(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pm", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "BT700"}]`,
		`[{"id": "dev-2", "name": "dev-2", "hardwareModel": "BT700"}]`)
	eq(t, dsts(g2.Deps["Policy:pm"]), map[string]string{"Device:dev-1": "deviceModel", "Device:dev-2": "deviceModel"})
	out := g2.NeededBy("Device:dev-1")
	eq(t, len(out), 1)
	eq(t, []string{out[0].Key, routes(out[0])}, []string{"Policy:pm", "deviceModel"})
}

func TestAFamilyPolicyLinksEveryDeviceOfThatFamily(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pf", "policyDeploymentScope": "FAMILY_MODEL", "policyFamilyId": "BT Adapter Group"}]`,
		`[{"id": "dev-2", "name": "dev-2", "model": {"hardwareFamily": {"policyFamilyId": "BT Adapter Group"}}}]`)
	eq(t, dsts(g2.Deps["Policy:pf"]), map[string]string{"Device:dev-1": "policyFamilyId", "Device:dev-2": "policyFamilyId"})
}

func TestAFamilyPolicyDoesNotMatchTheDevicesDisplayFamily(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pf", "policyDeploymentScope": "FAMILY_MODEL", "policyFamilyId": "BT Adapter Family"}]`, "")
	eq(t, len(g2.Deps["Policy:pf"]), 0)
}

func TestADeviceWithoutAModelOrFamilyIsSkippedQuietly(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pf", "policyDeploymentScope": "FAMILY_MODEL", "policyFamilyId": "BT Adapter Group"}]`,
		`[{"id": "a", "name": "a", "model": {"hardwareFamily": null}}, {"id": "b", "name": "b", "model": null}, {"id": "c", "name": "c"}]`)
	eq(t, dsts(g2.Deps["Policy:pf"]), map[string]string{"Device:dev-1": "policyFamilyId"})
}

func TestOnlyTheMatchingScopeLinksByName(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pd", "policyDeploymentScope": "DEVICE", "deviceId": "dev-orphan", "deviceModel": "BT700", "policyFamilyId": "BT Adapter Group"}]`, "")
	eq(t, g2.Deps["Policy:pd"], []Edge{{"Policy:pd", "Device:dev-orphan", "deviceId"}})
}

func TestNamesMatchExactly(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "lc", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "bt700"},
		{"policyId": "pre", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "BT70"}]`,
		`[{"id": "nr", "name": "nr", "hardwareModel": "BT700 NR"}]`)
	eq(t, len(g2.Deps["Policy:lc"])+len(g2.Deps["Policy:pre"]), 0)
}

func TestANameNoDeviceHasMakesNoEdgeAndNoDanglingReference(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "px", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "Studio X52"},
		{"policyId": "pn", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": null}]`, "")
	eq(t, len(g2.Needs("Policy:px"))+len(g2.Needs("Policy:pn")), 0)
}

func TestDevicesWithASynthesisedIDAreLinkedToo(t *testing.T) {
	g2 := policyGraph(t, `[{"policyId": "pm", "policyDeploymentScope": "DEVICE_MODEL", "deviceModel": "BT700"}]`,
		`[{"id": "dev-1", "name": "dup", "hardwareModel": "BT700"}]`)
	eq(t, dsts(g2.Deps["Policy:pm"]), map[string]string{"Device:dev-1": "deviceModel", "Device:dev-1#2": "deviceModel"})
	if _, ok := byKey(g2.NeededBy("Device:dev-1#2"))["Policy:pm"]; !ok {
		t.Fatal("not reached")
	}
}

func TestBuildGraphErrorsInsteadOfPanicking(t *testing.T) {
	cases := map[string]*Snapshot{}
	s := loadFixture(t)
	s.Tables["sites"] = json1
	cases["sites is not a list"] = s
	cases["a row in rooms is not an object"] = edited(t, "add", "rooms", `[5]`)
	cases["Device.lensTags has a reference with no id"] = edited(t, "add", "devices", `[{"id": "x", "lensTags": [{}]}]`)
	cases["Device.site has a reference with no id"] = edited(t, "add", "devices", `[{"id": "x", "site": "site-a"}]`)
	cases["Device.groupMembership is not a list"] = edited(t, "add", "devices", `[{"id": "x", "groupMembership": "g"}]`)
	for want, s := range cases {
		_, err := BuildGraph(s)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	var ae *ApiError
	if _, err := BuildGraph(cases["sites is not a list"]); errors.As(err, &ae) {
		t.Fatal("a graph error is not an ApiError")
	}
}

func jsonNumber1() any { v, _ := Decode([]byte("1")); return v }

func TestCompleteErrorIsVerbatimFromPython(t *testing.T) {
	s := loadFixture(t)
	setComplete(s, map[string]any{"rooms": "<drop>", "policies": "false"})
	s.Complete = append(s.Complete, Field{"zz", true}, Field{"aa", json1})
	_, err := BuildGraph(s)
	eq(t, err.Error(), "snapshot 'complete' must map exactly ['device_groups', 'devices', 'policies', 'resource_files', 'rooms', 'sites', 'tags', 'user_groups', 'users'] to booleans; missing ['rooms'], unknown ['aa', 'zz'], non-boolean {'policies': 'false', 'aa': 1}")
}

// A policy setting names a resource file by its file name (a background image, a config file), alone or at the
// end of a path or URL; any other text, such as a longer name ending the same way, is no link.
func TestAPolicyNeedsTheResourceFilesItsSettingsName(t *testing.T) {
	s := edited(t, "set", "policies", `[{"policyId": "pw", "name": "Walls", "policyDeploymentScope": "DEVICE", "deviceId": "dev-1",
		"configurationAttributes": [
			{"name": "device.background.image", "currentValue": "wallpaper.png", "paramArray": null, "param2DArray": null},
			{"name": "device.provisioning.file", "currentValue": null,
				"paramArray": [{"currentValue": "https://files.example/x/cfg%20a.xml"}], "param2DArray": [{"currentValue": "/res/dir.xml"}]},
			{"name": "other", "currentValue": "my-wallpaper.png"}]}]`,
		"set", "resource_files", `[{"fileName": "wallpaper.png"}, {"fileName": "cfg a.xml"}, {"fileName": "dir.xml"}, {"fileName": "unused.png"}]`)
	g := mustGraph(t, s)
	eq(t, dsts(g.Deps["Policy:pw"]), map[string]string{"Device:dev-1": "deviceId",
		"ResourceFile:wallpaper.png": "device.background.image", "ResourceFile:cfg a.xml": "device.provisioning.file",
		"ResourceFile:dir.xml": "device.provisioning.file"})
	eq(t, keysOf(g.NeededBy("ResourceFile:wallpaper.png")), []string{"Policy:pw"})
	eq(t, len(g.NeededBy("ResourceFile:unused.png")), 0)
	eq(t, g.Records["ResourceFile:wallpaper.png"].Name, "wallpaper.png")
	if !DependentTypes["ResourceFile"]["Policy"] {
		t.Fatal("a policy can depend on a resource file: its used-by must say may be incomplete")
	}
}

// A user group's policies point at it (BuildGraph adds them, not an edge rule).
func TestAUserGroupCanBeNeededByAPolicy(t *testing.T) {
	eq(t, DependentTypes["UserGroup"]["Policy"], true)
}
