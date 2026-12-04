package main

import (
	"strings"
	"testing"
)

// R is a reached record whose name equals its id.
func R(typ, id string, hop int) Reached {
	return Reached{Key(typ, id), &Record{id, typ, id, Obj{}}, hop, nil}
}

func siteASelection(t *testing.T) (*Graph, string, []Reached, []Reached) {
	g := fixtureGraph(t)
	sel := "Site:site-a"
	return g, sel, g.Needs(sel), g.NeededBy(sel)
}

func TestMarksFor(t *testing.T) {
	g, sel, needs, neededBy := siteASelection(t)
	m := MarksFor(sel, needs, neededBy)
	eq(t, m[sel], "●")
	eq(t, m["Tag:tag-mtr"], "▲")
	eq(t, m["Room:room-1"], "▼")
	eq(t, byKey(neededBy)["Policy:pol-1"].Hop, 2)
	eq(t, m["Policy:pol-1"], "▽")
	eq(t, m["Room:room-unrelated"], "")
	s := "Device:dev-child"
	eq(t, MarksFor(s, g.Needs(s), g.NeededBy(s))["Site:site-a"], "▲") // an indirect dependency is still up
}

func TestAKeyInBothClosuresGetsTheUpMark(t *testing.T) {
	g := fixtureGraph(t)
	a := "Device:dev-x"
	n, nb := g.Needs(a), g.NeededBy(a)
	if _, ok := byKey(n)["Device:dev-y"]; !ok {
		t.Fatal("not in needs")
	}
	if _, ok := byKey(nb)["Device:dev-y"]; !ok {
		t.Fatal("not in needed by")
	}
	eq(t, MarksFor(a, n, nb)["Device:dev-y"], "▲")
}

func TestCascadeGlyph(t *testing.T) {
	eq(t, []string{CascadeGlyph("needs", 1), CascadeGlyph("needs", 3), CascadeGlyph("used by", 1), CascadeGlyph("used by", 2)},
		[]string{"▲", "▲", "▼", "▽"})
	_, sel, needs, neededBy := siteASelection(t)
	for _, r := range needs {
		eq(t, MarksFor(sel, needs, nil)[r.Key], CascadeGlyph("needs", r.Hop))
	}
	for _, r := range neededBy {
		eq(t, MarksFor(sel, nil, neededBy)[r.Key], CascadeGlyph("used by", r.Hop))
	}
}

func TestGroupHeader(t *testing.T) {
	eq(t, GroupHeader("Policy", 11, false), "Policies (11?)")
	eq(t, GroupHeader("Policy", 11, true), "Policies (11)")
	eq(t, GroupHeader("Tag", 0, true), "Tags (0)")
	eq(t, GroupHeader("DeviceGroup", 2, true), "Device groups (2)")
	var types []string
	for _, p := range Plural {
		types = append(types, p[0])
	}
	eq(t, types, []string{"Site", "Room", "Tag", "Device", "Policy", "DeviceGroup", "User", "UserGroup", "ResourceFile"})
}

func set(ts ...string) map[string]bool {
	out := map[string]bool{}
	for _, t := range ts {
		out[t] = true
	}
	return out
}

func TestCascadeHeader(t *testing.T) {
	eq(t, CascadeHeader("needs", []Reached{R("Tag", "a", 1), R("Tag", "b", 1)}, set(), "Device"), "▲ needs (2)")
	eq(t, CascadeHeader("used by", []Reached{R("Tag", "a", 1), R("Tag", "b", 2), R("Tag", "c", 2)}, set(), "Site"), "▼ used by (1 direct, 3 total)")
	eq(t, CascadeHeader("used by", []Reached{R("Policy", "p", 1)}, set("Policy"), "Device"), "▼ used by (1) — may be incomplete")
	eq(t, CascadeHeader("needs", []Reached{R("Tag", "a", 1)}, set("Policy"), "Device"), "▲ needs (1)")
	eq(t, CascadeHeader("needs", nil, set("Policy"), "Device"), "▲ needs (0)")
	g := fixtureGraph(t)
	if h := CascadeHeader("used by", g.NeededBy("Device:dev-1"), g.IncompleteTypes(), "Device"); !strings.HasSuffix(h, "may be incomplete") {
		t.Fatal(h)
	}
}

func TestUsedByCaveat(t *testing.T) {
	eq(t, CascadeHeader("used by", nil, set("Policy"), "Device"), "▼ used by (0) — may be incomplete")
	eq(t, CascadeHeader("used by", nil, set("Policy"), "Site"), "▼ used by (0) — may be incomplete")
	for _, ty := range []string{"Tag", "Room", "Policy"} {
		eq(t, CascadeHeader("used by", nil, set("Policy"), ty), "▼ used by (0)")
	}
	for _, ty := range []string{"Tag", "Room", "Site", "Device"} {
		if h := CascadeHeader("used by", nil, set("Device"), ty); !strings.HasSuffix(h, "may be incomplete") {
			t.Error(ty, h)
		}
	}
	eq(t, CascadeHeader("needs", nil, set("Policy"), "Device"), "▲ needs (0)")
	eq(t, CascadeHeader("used by", nil, set(), "Device"), "▼ used by (0)")
	g := fixtureGraph(t)
	eq(t, len(g.NeededBy("Device:dev-orphan")), 0)
	eq(t, CascadeHeader("used by", g.NeededBy("Device:dev-orphan"), g.IncompleteTypes(), "Device"), "▼ used by (0) — may be incomplete")
}

func TestUsedByCaveatIsTransitive(t *testing.T) {
	gr := mustGraph(t, edited(t, "add", "devices", `[{"id": "dev-clean", "name": "dev-clean", "site": null, "room": {"id": "room-2"}, "lensTags": [], "containers": []}]`))
	nb := gr.NeededBy("Room:room-2")
	eq(t, len(nb), 1)
	eq(t, nb[0].Record.Type, "Device")
	eq(t, CascadeHeader("used by", nb, gr.IncompleteTypes(), "Room"), "▼ used by (1) — may be incomplete")
	g := fixtureGraph(t)
	eq(t, CascadeHeader("used by", g.NeededBy("Room:room-2"), g.IncompleteTypes(), "Room"), "▼ used by (0)")
	eq(t, CascadeHeader("used by", []Reached{R("Device", "d", 1)}, set("Policy"), "Room"), "▼ used by (1) — may be incomplete")
	eq(t, CascadeHeader("used by", []Reached{R("Device", "d", 1)}, set("Tag"), "Room"), "▼ used by (1)")
}

func TestTenantLine(t *testing.T) {
	eq(t, TenantLine(Obj{{"id", "acme-1234"}, {"name", "Acme Corp"}}, map[string]int{"Site": 14, "Room": 28, "Tag": 9, "Device": 312, "Policy": 11}, set()),
		"Tenant: Acme Corp (acme-1234) — 312 devices · 14 sites · 28 rooms · 9 tags · 11 policies")
	out := TenantLine(Obj{{"id", "t"}, {"name", "T"}}, map[string]int{"Site": 1, "Room": 2, "Tag": 3, "Device": 4, "Policy": 5}, set("Policy", "Device"))
	if !strings.HasSuffix(out, "4? devices · 1 sites · 2 rooms · 3 tags · 5? policies") {
		t.Fatal(out)
	}
	g := fixtureGraph(t)
	eq(t, TenantLine(g.Tenant, g.Counts(), g.IncompleteTypes()),
		"Tenant: Fixture Tenant (tenant-1) — 7 devices · 2 sites · 3 rooms · 2 tags · 3? policies · 1 device groups · 1? users · 1? user groups · 1 resource files")
	if !strings.Contains(TenantLine(Obj{}, g.Counts(), set()), "Tenant: ? (?)") {
		t.Fatal("invented a tenant name")
	}
}

func rowsOf(t *testing.T, g *Graph, k string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range DetailRows(g.Records[k], g.Records) {
		out[r[0]] = r[1]
	}
	return out
}

func TestDetailRows(t *testing.T) {
	g := fixtureGraph(t)
	o := rowsOf(t, g, "Device:dev-orphan")
	eq(t, []string{o["site"], o["lensTags"], o["hardwareFamily"], o["hardwareModel"], o["model"]}, []string{"—", "—", "—", "—", "—"})
	d := rowsOf(t, g, "Device:dev-1")
	eq(t, []string{d["hardwareFamily"], d["hardwareModel"], d["model.hardwareFamily.policyFamilyId"]}, []string{"BT Adapter Family", "BT700", "BT Adapter Group"})
	eq(t, []string{d["site"], d["room"], d["lensTags"]}, []string{"Berlin HQ (site-a)", "3.14 Standup (room-1)", "mtr (tag-mtr), tag-fin"})
	eq(t, []string{d["groupMembership"], d["user"]}, []string{"Meeting rooms (group-1)", "Ada (user-1)"})
	eq(t, rowsOf(t, g, "Policy:pol-1")["deviceId"], "Device-42 (dev-1)")
	eq(t, rowsOf(t, g, "Policy:pol-site")["siteId"], "Berlin HQ (site-a)")
	pg := rowsOf(t, g, "Policy:pol-group")
	eq(t, []string{pg["groupId"], pg["policyId"]}, []string{"Meeting rooms (group-1)", "pol-group"})
	eq(t, rowsOf(t, g, "User:user-1")["groups"], "Admins (ugrp-1)")
	eq(t, rowsOf(t, g, "Device:dev-dangling")["site"], "site-missing (not in snapshot)")
	// names, not ids: never "(not in snapshot)"
	p := &Record{"pm", "Policy", "pm", Obj{{"policyId", "pm"}, {"deviceModel", "BT700"}, {"policyFamilyId", "BT Adapter Family"}}}
	pr := DetailRows(p, g.Records)
	eq(t, pr[1:], [][2]string{{"deviceModel", "BT700"}, {"policyFamilyId", "BT Adapter Family"}})
	// rows keep the API's field order
	var order []string
	for _, r := range DetailRows(g.Records["Device:dev-1"], g.Records) {
		order = append(order, r[0])
	}
	eq(t, order, []string{"id", "name", "site", "room", "lensTags", "containers", "hardwareFamily", "hardwareModel", "model.hardwareFamily.policyFamilyId", "groupMembership", "user"})
}

func TestDetailRowsResolveByTheFieldsTypeNotByTheBareID(t *testing.T) {
	g2 := mustGraph(t, edited(t, "add", "tags", `[{"id": "room-1", "name": "A Tag"}]`))
	d := &Record{"d", "Device", "d", jsonRows(t, `[{"id": "d", "name": "d", "room": {"id": "room-1"}, "lensTags": [{"id": "room-1"}]}]`)[0].(Obj)}
	rows := map[string]string{}
	for _, r := range DetailRows(d, g2.Records) {
		rows[r[0]] = r[1]
	}
	eq(t, []string{rows["room"], rows["lensTags"]}, []string{"3.14 Standup (room-1)", "A Tag (room-1)"})
}

func TestDetailRowsShowScalarsLikePython(t *testing.T) {
	r := &Record{"x", "Tag", "x", jsonRows(t, `[{"id": "x", "on": true, "off": false, "n": 3, "list": [{"a": "Büro"}, 2], "empty": {}}]`)[0].(Obj)}
	rows := map[string]string{}
	for _, row := range DetailRows(r, nil) {
		rows[row[0]] = row[1]
	}
	eq(t, []string{rows["on"], rows["off"], rows["n"], rows["list"], rows["empty"]}, []string{"True", "False", "3", `{"a":"Büro"}, 2`, "—"})
}

func TestSyntheticIDs(t *testing.T) {
	g := fixtureGraph(t)
	if IsSynthetic(g.Records["User:user-1"]) || IsSynthetic(g.Records["Policy:pol-1"]) {
		t.Fatal("a real id flagged")
	}
	if _, ok := rowsOf(t, g, "Policy:pol-1")["lens-dump id"]; ok {
		t.Fatal("lens-dump id row on a real id")
	}
	s := loadFixture(t)
	base := s.Tables["policies"].([]any)[0].(Obj)
	anon := append(Obj{}, base...)
	for i := range anon {
		if anon[i].Key == "policyId" || anon[i].Key == "name" {
			anon[i].Val = nil
		}
	}
	s.Tables["policies"] = []any{base, append(Obj{}, base...), anon}
	g2 := mustGraph(t, s)
	r := g2.Records["Policy:<no id>"]
	if !IsSynthetic(r) || !IsSynthetic(g2.Records["Policy:pol-1#2"]) || IsSynthetic(g2.Records["Policy:pol-1"]) {
		t.Fatal("synthetic flags wrong")
	}
	rows := DetailRows(r, g2.Records)
	eq(t, rows[0][0], "lens-dump id")
	eq(t, rows[0][1], "<no id> — synthesised by lens-dump; the record has no unique id of its own")
	eq(t, rowsOf(t, g2, "Policy:<no id>")["policyId"], "—")
}

func TestLegend(t *testing.T) {
	eq(t, Legend, "● selection  ▲ selection needs this  ▼ this needs selection  ▽ indirectly  / filter")
}

func recs(t *testing.T, js string) (map[string]*Record, []string) {
	out, keys := map[string]*Record{}, []string{}
	for _, d := range jsonRows(t, js) {
		o := d.(Obj)
		id, _ := o.Get("id")
		k := Key("Device", id.(string))
		out[k] = &Record{id.(string), "Device", id.(string), o}
		keys = append(keys, k)
	}
	return out, keys
}

func TestDeviceGroupsNestFamilyThenModelWithTheUnknownLast(t *testing.T) {
	r, keys := recs(t, `[{"id": "a", "hardwareFamily": "Studio X Family Small", "hardwareModel": "Studio X32"},
		{"id": "b", "hardwareFamily": "BT Adapter Family", "hardwareModel": "BT700"},
		{"id": "c", "hardwareFamily": "BT Adapter Family", "hardwareModel": "BT700"},
		{"id": "d", "hardwareFamily": null, "hardwareModel": "HP LD5512"},
		{"id": "e"},
		{"id": "f", "hardwareFamily": "Studio X Family Small", "hardwareModel": null}]`)
	eq(t, DeviceGroups(r, keys), []FamilyGroup{
		{"BT Adapter Family", 2, []ModelGroup{{"BT700", []string{"Device:b", "Device:c"}}}},
		{"Studio X Family Small", 2, []ModelGroup{{"Studio X32", []string{"Device:a"}}, {"(no model)", []string{"Device:f"}}}},
		{"(no family)", 2, []ModelGroup{{"HP LD5512", []string{"Device:d"}}, {"(no model)", []string{"Device:e"}}}},
	})
	r, _ = recs(t, `[{"id": "a", "hardwareFamily": "F1", "hardwareModel": "M1"}, {"id": "b", "hardwareFamily": "F2", "hardwareModel": "M2"}]`)
	eq(t, DeviceGroups(r, []string{"Device:b"}), []FamilyGroup{{"F2", 1, []ModelGroup{{"M2", []string{"Device:b"}}}}})
}
