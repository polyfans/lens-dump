package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func whys(set []Included) map[string]string {
	out := map[string]string{}
	for _, x := range set {
		out[x.Key] = x.Why
	}
	return out
}

func TestADeviceBringsWhatItNeedsAndThePoliciesOnIt(t *testing.T) {
	eq(t, whys(fixtureGraph(t).MigrationSet([]string{"Device:dev-1"})), map[string]string{
		"Device:dev-1":        "selected",
		"Site:site-a":         "needed by Device-42",
		"Room:room-1":         "needed by Device-42",
		"Tag:tag-mtr":         "needed by Device-42",
		"Tag:tag-fin":         "needed by Device-42",
		"DeviceGroup:group-1": "needed by Device-42",
		"User:user-1":         "needed by Device-42",
		"UserGroup:ugrp-1":    "needed by Ada",
		"Policy:pol-1":        "applies to Device-42",
		"Policy:pol-site":     "applies to Berlin HQ",
		"Policy:pol-group":    "applies to Meeting rooms",
		"Policy:ugp-bt":       "applies to Admins", // a BT700 whose user is in Admins
	})
}

func TestAPolicyComesAlone(t *testing.T) {
	eq(t, fixtureGraph(t).MigrationSet([]string{"Policy:pol-1"}), []Included{{"Policy:pol-1", "Policy", "pol-1", "pol-1", "selected", false, false}})
}

func TestASiteDoesNotBringWhatUsesIt(t *testing.T) {
	eq(t, whys(fixtureGraph(t).MigrationSet([]string{"Site:site-a"})), map[string]string{
		"Site:site-a": "selected", "Tag:tag-mtr": "needed by Berlin HQ", "Policy:pol-site": "applies to Berlin HQ"})
}

func TestAFamilyPolicyDoesNotFanOut(t *testing.T) {
	g := policyGraph(t, `[{"policyId": "pf", "name": "pf", "policyDeploymentScope": "FAMILY_MODEL", "policyFamilyId": "BT Adapter Group"}]`,
		`[{"id": "dev-2", "name": "dev-2", "model": {"hardwareFamily": {"policyFamilyId": "BT Adapter Group"}}}]`)
	w := whys(g.MigrationSet([]string{"Device:dev-1"}))
	eq(t, w["Policy:pf"], "applies to Device-42")
	if _, ok := w["Device:dev-2"]; ok {
		t.Fatal("the family policy pulled in another device")
	}
}

// Site and group policies are mostly per model or per family (live 2026-12-13: "Studio X52 Site(…) Settings
// Policy" carries deviceModel "Studio X52"; FAMILY_SITE/FAMILY_GROUP ones a policyFamilyId). A device brings only
// those that fit it, or a TC10 at the X52's site would bring the X52's settings. A ticked site or group brings all.
func TestASiteOrGroupPolicyForAnotherModelOrFamilyStaysBehind(t *testing.T) {
	g := policyGraph(t, `[
		{"policyId": "s-own", "name": "s-own", "policyDeploymentScope": "SITE", "siteId": "site-a", "deviceModel": "BT700"},
		{"policyId": "s-all", "name": "s-all", "policyDeploymentScope": "SITE", "siteId": "site-a"},
		{"policyId": "s-x52", "name": "s-x52", "policyDeploymentScope": "SITE", "siteId": "site-a", "deviceModel": "Studio X52"},
		{"policyId": "fs-own", "name": "fs-own", "policyDeploymentScope": "FAMILY_SITE", "siteId": "site-a", "deviceModel": "", "policyFamilyId": "BT Adapter Group"},
		{"policyId": "fs-avp", "name": "fs-avp", "policyDeploymentScope": "FAMILY_SITE", "siteId": "site-a", "policyFamilyId": "Android Video Platform Group"},
		{"policyId": "g-x52", "name": "g-x52", "policyDeploymentScope": "GROUP", "groupId": "group-1", "deviceModel": "Studio X52"},
		{"policyId": "fg-avp", "name": "fg-avp", "policyDeploymentScope": "FAMILY_GROUP", "groupId": "group-1", "policyFamilyId": "Android Video Platform Group"}]`, "")
	got := func(sel string) []string {
		var ps []string
		for _, x := range g.MigrationSet([]string{sel}) {
			if x.Type == "Policy" {
				ps = append(ps, x.ID+": "+x.Why)
			}
		}
		return ps
	}
	eq(t, got("Device:dev-1"), []string{"s-own: applies to Berlin HQ", "s-all: applies to Berlin HQ", "fs-own: applies to Berlin HQ", "ugp-bt: applies to Admins"})
	eq(t, got("Site:site-a"), []string{"s-own: applies to Berlin HQ", "s-all: applies to Berlin HQ", "s-x52: applies to Berlin HQ", "fs-own: applies to Berlin HQ", "fs-avp: applies to Berlin HQ"})
	eq(t, got("DeviceGroup:group-1"), []string{"g-x52: applies to Meeting rooms", "fg-avp: applies to Meeting rooms"})
}

// A device brings the policies of its user's user groups like those of its site: only the ones for its model.
func TestAUserGroupPolicyForAnotherModelStaysBehind(t *testing.T) {
	g2 := mustGraph(t, edited(t, "set", "policies", `[]`, "add", "devices", `[{"id": "dev-x", "name": "dev-x", "hardwareModel": "Studio X52"}]`, // a model the tenant knows
		"set", "user_groups", `[{"id": "ugrp-1", "name": "Admins", "policies": [
			{"id": "u-bt", "name": "BT700 Device User Group(Admins) Update Policy", "type": "user_group"},
			{"id": "u-x52", "name": "Studio X52 Device User Group(Admins) Settings Policy", "type": "user_group"},
			{"id": "u-any", "name": "Everything for Admins", "type": "user_group"}]}]`))
	var ps []string
	for _, x := range g2.MigrationSet([]string{"Device:dev-1"}) {
		if x.Type == "Policy" {
			ps = append(ps, x.ID+": "+x.Why)
		}
	}
	eq(t, ps, []string{"u-bt: applies to Admins", "u-any: applies to Admins"})
	eq(t, len(g2.MigrationSet([]string{"UserGroup:ugrp-1"})), 4) // a ticked user group brings all three
}

func TestMissingKeysStayAndAreMarked(t *testing.T) {
	set := fixtureGraph(t).MigrationSet([]string{"Device:gone", "Device:dev-dangling"})
	eq(t, set[0], Included{"Device:gone", "Device", "gone", "Device:gone", "selected", true, false})
	for _, x := range set {
		if x.Key == "Site:site-missing" {
			eq(t, x, Included{"Site:site-missing", "Site", "site-missing", "Site:site-missing", "needed by dev-dangling", true, true})
			return
		}
	}
	t.Fatal("dangling need not listed")
}

func TestSelectedFirstThenReachOrderAndNoDuplicates(t *testing.T) {
	set := fixtureGraph(t).MigrationSet([]string{"Tag:tag-mtr", "Device:dev-1", "Device:dev-1"})
	eq(t, []any{set[0].Key, set[0].Why, set[0].Implied}, []any{"Tag:tag-mtr", "selected", true})
	eq(t, []any{set[1].Key, set[1].Why, set[1].Implied}, []any{"Device:dev-1", "selected", false})
	seen := map[string]bool{}
	for _, x := range set {
		if seen[x.Key] {
			t.Fatal("twice:", x.Key)
		}
		seen[x.Key] = true
	}
}

func TestMayBeIncomplete(t *testing.T) {
	g := fixtureGraph(t)
	eq(t, g.MigrationMayBeIncomplete(g.MigrationSet([]string{"Device:dev-1"})), true)
	eq(t, g.MigrationMayBeIncomplete(g.MigrationSet([]string{"Tag:tag-mtr"})), false)
	eq(t, g.MigrationMayBeIncomplete(g.MigrationSet([]string{"Policy:pol-1"})), false)
	s := loadFixture(t)
	all := map[string]any{}
	for _, st := range Stages {
		all[st] = true
	}
	setComplete(s, all)
	g2 := mustGraph(t, s)
	eq(t, g2.MigrationMayBeIncomplete(g2.MigrationSet([]string{"Device:dev-1"})), false)
}

// dev-x and dev-y contain each other. Ticking one must not lock its own box, and ticking both must leave a way out.
func TestACycleNeverLocksATick(t *testing.T) {
	g := fixtureGraph(t)
	implied := func(set []Included, k string) bool {
		for _, x := range set {
			if x.Key == k {
				return x.Implied
			}
		}
		t.Fatal("not in set:", k)
		return false
	}
	one := g.MigrationSet([]string{"Device:dev-x"})
	eq(t, []bool{implied(one, "Device:dev-x"), implied(one, "Device:dev-y")}, []bool{false, true})
	both := g.MigrationSet([]string{"Device:dev-x", "Device:dev-y"})
	eq(t, []bool{implied(both, "Device:dev-x"), implied(both, "Device:dev-y")}, []bool{false, false})
}

func fixtureCopy(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "copy.snapshot.json")
	os.WriteFile(p, readFixture(t), 0o600)
	return p
}

func openTicks(t *testing.T, snapPath, ticksPath string, inSnapshot bool) (*Ticks, *Graph) {
	t.Helper()
	data, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := LoadSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	g := mustGraph(t, s)
	return OpenTicks(g, s, ticksPath, inSnapshot), g
}

func savedSelected(t *testing.T, path string) []string {
	t.Helper()
	b, _ := os.ReadFile(path)
	v, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if o, ok := v.(Obj); ok {
		if m, ok := o.Get("migration"); ok {
			v = m
		}
	}
	_, sel, err := ParseTicks(v)
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func TestASnapshotRoundTripsItsMigrationSection(t *testing.T) {
	s := loadFixture(t)
	s.Migration = fixtureGraph(t).TicksDocument([]string{"Device:dev-1"})
	b := s.JSON()
	back, err := LoadSnapshot(b)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, string(EncodePython(back.Migration)), string(EncodePython(s.Migration)))
	top, _ := Decode(b)
	eq(t, top.(Obj)[len(top.(Obj))-1].Key, "migration")
}

func TestTicksDocumentShape(t *testing.T) {
	d := fixtureGraph(t).TicksDocument([]string{"Device:dev-1"})
	var keys []string
	for _, f := range d {
		keys = append(keys, f.Key)
	}
	eq(t, keys, []string{"tenant", "selected", "included", "mayBeIncomplete"})
	eq(t, string(EncodePython(d[0].Val)), string(EncodePython(Obj{{"id", "tenant-1"}, {"name", "Fixture Tenant"}})))
	first := d[2].Val.([]any)[0].(Obj)
	eq(t, string(EncodePython(first)), string(EncodePython(Obj{{"key", "Device:dev-1"}, {"type", "Device"}, {"id", "dev-1"},
		{"name", "Device-42"}, {"why", "selected"}, {"missing", false}, {"implied", false}})))
	eq(t, d[3].Val, true)
}

func TestASnapshotWithoutTicksStaysByteIdentical(t *testing.T) {
	tk, _ := openTicks(t, fixturePath, filepath.Join(t.TempDir(), "m.json"), false)
	eq(t, string(tk.Export()), strings.TrimSuffix(string(readFixture(t)), "\n"))
}

func TestParseTicksRejectsWrongShapes(t *testing.T) {
	for _, js := range []string{`[]`, `{}`, `{"tenant":{"id":1},"selected":[]}`, `{"tenant":{"id":"t"},"selected":[1]}`, `{"tenant":{"id":"t"}}`} {
		v, _ := Decode([]byte(js))
		if _, _, err := ParseTicks(v); err == nil || !strings.Contains(err.Error(), "not a lens-dump ticks file") {
			t.Errorf("%s: %v", js, err)
		}
	}
}

func TestTicksSaveToMigrationJSONAndLoadBack(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	tk, _ := openTicks(t, fixturePath, m, false)
	if err := tk.Set("Device:dev-1", true); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(m)
	if runtime.GOOS != "windows" {
		eq(t, st.Mode().Perm(), os.FileMode(0o600))
	}
	eq(t, savedSelected(t, m), []string{"Device:dev-1"})
	again, _ := openTicks(t, fixturePath, m, false)
	s := again.State()
	eq(t, s.Selected, []string{"Device:dev-1"})
	eq(t, s.Included[0].Why, "selected")
	eq(t, s.Path, m)
	eq(t, s.MayBeIncomplete, true)
}

func TestTicksSaveIntoTheOpenedSnapshot(t *testing.T) {
	p := fixtureCopy(t)
	tk, _ := openTicks(t, p, p, true)
	tk.Set("Device:dev-1", true)
	eq(t, savedSelected(t, p), []string{"Device:dev-1"})
	again, _ := openTicks(t, p, p, true)
	eq(t, again.State().Selected, []string{"Device:dev-1"})
	again.Set("Device:dev-1", false)
	b, _ := os.ReadFile(p)
	eq(t, string(b), strings.TrimSuffix(string(readFixture(t)), "\n"))
}

func TestAnImpliedTickCannotBeUnticked(t *testing.T) {
	tk, _ := openTicks(t, fixturePath, filepath.Join(t.TempDir(), "m.json"), false)
	tk.Set("Device:dev-1", true)
	if err := tk.Set("Site:site-a", false); err == nil {
		t.Fatal("unticking an implied record was accepted")
	}
	if _, ok := whys(tk.State().Included)["Site:site-a"]; !ok {
		t.Fatal("site-a left the set")
	}
	if err := tk.Set("Device:nope", true); err == nil {
		t.Fatal("an unknown key was ticked")
	}
}

func TestATicksFileOfAnotherTenantIsNeitherLoadedNorOverwritten(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	orig := `{"tenant": {"id": "other", "name": "O"}, "selected": ["Device:dev-1"]}`
	os.WriteFile(m, []byte(orig), 0o600)
	tk, _ := openTicks(t, fixturePath, m, false)
	s := tk.State()
	if !strings.Contains(s.Blocked, "tenant O (other), not Fixture Tenant (tenant-1)") || len(s.Selected) != 0 {
		t.Fatalf("%+v", s)
	}
	if err := tk.Set("Tag:tag-fin", true); err == nil {
		t.Fatal("ticked into another tenant's file")
	}
	b, _ := os.ReadFile(m)
	eq(t, string(b), orig)
}

// A ticks file or migration section that cannot be read blocks the ticks, never the browsing.
func TestAnInvalidTicksFileIsBlockedAndUntouched(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	os.WriteFile(m, []byte("not json"), 0o600)
	tk, _ := openTicks(t, fixturePath, m, false)
	if !strings.Contains(tk.State().Blocked, "not a lens-dump ticks file") || tk.Set("Tag:tag-fin", true) == nil {
		t.Fatalf("%+v", tk.State())
	}
	b, _ := os.ReadFile(m)
	eq(t, string(b), "not json")
}

func TestADamagedMigrationSectionStillOpens(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.snapshot.json")
	orig := strings.TrimSuffix(strings.TrimSpace(string(readFixture(t))), "}") + ",\n  \"migration\": []\n}"
	os.WriteFile(p, []byte(orig), 0o600)
	tk, _ := openTicks(t, p, p, true)
	if !strings.Contains(tk.State().Blocked, "not a lens-dump ticks file") || tk.Set("Tag:tag-fin", true) == nil {
		t.Fatalf("%+v", tk.State())
	}
	b, _ := os.ReadFile(p)
	eq(t, string(b), orig)
	eq(t, string(tk.Export()), strings.TrimSuffix(string(readFixture(t)), "\n")) // Export gives a clean file
}

func TestAFailedSaveKeepsTheFileAndTheTick(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs mode bits and a non-root user")
	}
	dir := t.TempDir()
	m := filepath.Join(dir, "migration.json")
	tk, _ := openTicks(t, fixturePath, m, false)
	tk.Set("Tag:tag-fin", true)
	before, _ := os.ReadFile(m)
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := tk.Set("Device:dev-1", true); err == nil {
		t.Fatal("save into a read-only folder reported success")
	}
	s := tk.State()
	if s.SaveError == "" || len(s.Selected) != 2 {
		t.Fatalf("%+v", s)
	}
	after, _ := os.ReadFile(m)
	eq(t, string(after), string(before))
	entries, _ := os.ReadDir(dir)
	eq(t, len(entries), 1)
	os.Chmod(dir, 0o700)
	if err := tk.Set("Device:dev-1", false); err != nil || tk.State().SaveError != "" {
		t.Fatal("a later good save did not clear the error", err)
	}
}

func TestSavingKeepsSelectedKeysNotInTheData(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	os.WriteFile(m, []byte(`{"tenant": {"id": "tenant-1"}, "selected": ["Device:gone"]}`), 0o600)
	tk, _ := openTicks(t, fixturePath, m, false)
	if err := tk.Set("Tag:tag-fin", true); err != nil {
		t.Fatal(err)
	}
	eq(t, savedSelected(t, m), []string{"Device:gone", "Tag:tag-fin"})
	if err := tk.Set("Device:gone", false); err != nil { // a missing key can still be unticked
		t.Fatal(err)
	}
	eq(t, savedSelected(t, m), []string{"Tag:tag-fin"})
}

// Two windows on the same file, or a file refreshed by another run: never overwrite what this process did not see.
func TestASaveNeverOverwritesAFileChangedOnDisk(t *testing.T) {
	p := fixtureCopy(t)
	a, _ := openTicks(t, p, p, true)
	b, _ := openTicks(t, p, p, true)
	if err := a.Set("Device:dev-1", true); err != nil {
		t.Fatal(err)
	}
	err := b.Set("Policy:pol-1", true)
	if err == nil || !strings.Contains(b.State().SaveError, "changed on disk since it was opened") {
		t.Fatal(err, b.State().SaveError)
	}
	eq(t, savedSelected(t, p), []string{"Device:dev-1"})
	if err := a.Set("Tag:tag-fin", true); err != nil { // the process that wrote it last carries on
		t.Fatal(err)
	}
	m := filepath.Join(t.TempDir(), "migration.json")
	c, _ := openTicks(t, fixturePath, m, false)
	os.WriteFile(m, []byte(`{"tenant": {"id": "tenant-1"}, "selected": []}`), 0o600) // appeared after start
	if err := c.Set("Device:dev-1", true); err == nil {
		t.Fatal("overwrote a ticks file that appeared after start")
	}
}

func TestAReadOnlyFileIsNotReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs mode bits and a non-root user")
	}
	p := fixtureCopy(t)
	os.Chmod(p, 0o444)
	tk, _ := openTicks(t, p, p, true)
	if err := tk.Set("Device:dev-1", true); err == nil || !strings.Contains(tk.State().SaveError, "read-only") {
		t.Fatal(err, tk.State().SaveError)
	}
	st, _ := os.Stat(p)
	eq(t, st.Mode().Perm(), os.FileMode(0o444))
	b, _ := os.ReadFile(p)
	eq(t, string(b), string(readFixture(t)))
}

func TestANumericTenantIDIsSavedAsText(t *testing.T) {
	s := loadFixture(t)
	n, _ := Decode([]byte("7"))
	for i := range s.Tenant {
		if s.Tenant[i].Key == "id" {
			s.Tenant[i].Val = n
		}
	}
	m := filepath.Join(t.TempDir(), "migration.json")
	g := mustGraph(t, s)
	if err := OpenTicks(g, s, m, false).Set("Device:dev-1", true); err != nil {
		t.Fatal(err)
	}
	again := OpenTicks(g, s, m, false).State()
	if again.Blocked != "" {
		t.Fatal(again.Blocked)
	}
	eq(t, again.Selected, []string{"Device:dev-1"})
}

func TestATickListedTwiceIsReadOnce(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	os.WriteFile(m, []byte(`{"tenant": {"id": "tenant-1"}, "selected": ["Tag:tag-fin", "Tag:tag-fin"]}`), 0o600)
	tk, _ := openTicks(t, fixturePath, m, false)
	eq(t, tk.State().Selected, []string{"Tag:tag-fin"})
	if err := tk.Set("Tag:tag-fin", false); err != nil {
		t.Fatal(err)
	}
	eq(t, len(tk.State().Selected), 0)
}

// A synthesised key is made up from the record's position: a later snapshot may give it to another record.
func TestARecordWithASynthesisedIDCannotBeTicked(t *testing.T) {
	s := loadFixture(t)
	base := s.Tables["policies"].([]any)[0].(Obj)
	s.Tables["policies"] = []any{base, append(Obj{}, base...)}
	g := mustGraph(t, s)
	tk := OpenTicks(g, s, filepath.Join(t.TempDir(), "m.json"), false)
	if err := tk.Set("Policy:pol-1#2", true); err == nil || !strings.Contains(err.Error(), "no id of its own") {
		t.Fatal(err)
	}
	if err := tk.Set("Policy:pol-1", true); err != nil {
		t.Fatal(err)
	}
}

// The tick handler tells a refusal (409) from a failed save (200, reported in the state) by the error itself.
func TestAFailedSaveIsAnErrNotSaved(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	tk, _ := openTicks(t, fixturePath, m, false)
	os.WriteFile(m, []byte(`{"tenant": {"id": "tenant-1"}, "selected": []}`), 0o600) // changed on disk
	if err := tk.Set("Device:dev-1", true); !errors.Is(err, errNotSaved) {
		t.Fatal(err)
	}
	if err := tk.Set("Device:nope", true); err == nil || errors.Is(err, errNotSaved) {
		t.Fatal(err)
	}
}

// --save-snapshot is "save as": the ticks are kept in the new file, starting from the ones it would replace.
func TestAdoptCarriesTicksIntoTheSavedFile(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	os.WriteFile(m, []byte(`{"tenant": {"id": "tenant-1"}, "selected": ["Tag:tag-fin"]}`), 0o600)
	old, _ := openTicks(t, fixturePath, m, false)
	p := fixtureCopy(t)
	tk, _ := openTicks(t, p, p, true)
	tk.Adopt(old)
	eq(t, savedSelected(t, p), []string{"Tag:tag-fin"})
	eq(t, tk.State().Selected, []string{"Tag:tag-fin"})
}

// A device behaves the same only with the files its policies use: a policy brings those, and nothing else.
func TestAPolicyBringsTheResourceFilesItUses(t *testing.T) {
	s := edited(t, "set", "policies", `[{"policyId": "pw", "name": "Walls", "policyDeploymentScope": "DEVICE", "deviceId": "dev-1",
		"configurationAttributes": [{"name": "device.background.image", "currentValue": "wallpaper.png"}]}]`)
	g := mustGraph(t, s)
	w := whys(g.MigrationSet([]string{"Device:dev-1"}))
	eq(t, []string{w["Policy:pw"], w["ResourceFile:wallpaper.png"]}, []string{"applies to Device-42", "needed by Walls"})
	eq(t, whys(g.MigrationSet([]string{"Policy:pw"})), map[string]string{"Policy:pw": "selected", "ResourceFile:wallpaper.png": "needed by Walls"})
	eq(t, whys(g.MigrationSet([]string{"ResourceFile:wallpaper.png"})), map[string]string{"ResourceFile:wallpaper.png": "selected"})
}

// A group box ticks or unticks every record under it in one change and one save.
func TestSetManyTicksAndUnticksAGroupAtOnce(t *testing.T) {
	m := filepath.Join(t.TempDir(), "migration.json")
	tk, _ := openTicks(t, fixturePath, m, false)
	if err := tk.SetMany([]string{"Device:dev-1", "Tag:tag-fin", "Device:dev-1"}, true); err != nil {
		t.Fatal(err)
	}
	eq(t, savedSelected(t, m), []string{"Device:dev-1", "Tag:tag-fin"})
	// Unticking a group may take a record another tick pulls in: it stays in the set, pulled in, not ticked.
	if err := tk.SetMany([]string{"Tag:tag-fin", "Device:nope"}, false); err != nil {
		t.Fatal(err)
	}
	eq(t, tk.State().Selected, []string{"Device:dev-1"})
	// "Untick all": back to nothing.
	if err := tk.SetMany(tk.State().Selected, false); err != nil {
		t.Fatal(err)
	}
	eq(t, len(tk.State().Included), 0)
	eq(t, savedSelected(t, m), []string{})
}

func TestSetManyRefusesAllWhenOneKeyCannotBeTicked(t *testing.T) {
	tk, _ := openTicks(t, fixturePath, filepath.Join(t.TempDir(), "m.json"), false)
	if err := tk.SetMany([]string{"Tag:tag-fin", "Device:nope"}, true); err == nil {
		t.Fatal("an unknown key was accepted")
	}
	eq(t, len(tk.State().Selected), 0)
}

// largeTenant: 3000 devices of 10 models over 60 sites, 1000 users in 30 user groups with 5 policies each, and
// 500 site policies: the size a migration must stay usable at.
func largeTenant(t *testing.T) *Graph {
	var sites, devs, users, ugs, pols []string
	for i := 0; i < 60; i++ {
		sites = append(sites, fmt.Sprintf(`{"id": "s%d", "name": "s%d"}`, i, i))
	}
	for i := 0; i < 3000; i++ {
		devs = append(devs, fmt.Sprintf(`{"id": "d%d", "name": "d%d", "hardwareModel": "M%d", "site": {"id": "s%d"}, `+
			`"user": {"id": "u%d"}, "model": {"hardwareFamily": {"policyFamilyId": "F%d"}}}`, i, i, i%10, i%60, i%1000, i%10%3))
	}
	for i := 0; i < 1000; i++ {
		users = append(users, fmt.Sprintf(`{"user_id": "u%d", "name": "u%d", "groups": [{"id": "g%d"}]}`, i, i, i%30))
	}
	for i := 0; i < 30; i++ {
		var ps []string
		for j := 0; j < 5; j++ {
			ps = append(ps, fmt.Sprintf(`{"id": "gp%d-%d", "name": "M%d Device User Group(g%d) Policy", "type": "user_group"}`, i, j, j, i))
		}
		ugs = append(ugs, fmt.Sprintf(`{"id": "g%d", "name": "g%d", "policies": [%s]}`, i, i, strings.Join(ps, ", ")))
	}
	for i := 0; i < 500; i++ {
		pols = append(pols, fmt.Sprintf(`{"policyId": "p%d", "name": "p%d", "policyDeploymentScope": "SITE", "siteId": "s%d", "deviceModel": "M%d"}`, i, i, i%60, i%10))
	}
	rows := func(l []string) string { return "[" + strings.Join(l, ", ") + "]" }
	return mustGraph(t, edited(t, "set", "sites", rows(sites), "set", "devices", rows(devs), "set", "users", rows(users),
		"set", "user_groups", rows(ugs), "set", "policies", rows(pols)))
}

// Ticking every device of a 3000-device tenant took 35 s, and every later click as long again.
func TestAMigrationOfALargeTenantStaysQuick(t *testing.T) {
	if testing.Short() {
		t.Skip("large tenant")
	}
	g := largeTenant(t)
	var devs []string
	for _, k := range g.Keys {
		if g.Records[k].Type == "Device" {
			devs = append(devs, k)
		}
	}
	start := time.Now()
	set := g.MigrationSet(devs)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("MigrationSet of %d devices took %v", len(devs), d)
	}
	// Each device brings its site, user and user group, the site policies for its model and the user group
	// policies for its model. A user's devices are all of one model (u, u+1000, u+2000), so a user group's users
	// have one model between them: 15 groups bring one of their 5 policies, 15 (models M5-M9) none.
	eq(t, len(set), 60+3000+1000+30+500+15)
	start = time.Now()
	PolicyGroups(g, g.Keys)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("PolicyGroups took %v", d)
	}
}

// A GLOBAL policy names no device, site or group: it applies to every device of the tenant, or of the model or
// family it names.
func TestAGlobalPolicyAppliesToEveryDeviceItFits(t *testing.T) {
	g := policyGraph(t, `[{"policyId": "pg", "policyDeploymentScope": "GLOBAL"},
		{"policyId": "pg-x52", "policyDeploymentScope": "GLOBAL", "deviceModel": "Studio X52"},
		{"policyId": "pg-avp", "policyDeploymentScope": "GLOBAL", "policyFamilyId": "Android Video Platform Group"}]`,
		`[{"id": "dev-x52", "name": "dev-x52", "hardwareModel": "Studio X52", "model": {"hardwareFamily": {"policyFamilyId": "Android Video Platform Group"}}}]`)
	eq(t, len(g.Deps["Policy:pg"]), 8) // the fixture's 7 devices and dev-x52
	eq(t, dsts(g.Deps["Policy:pg-x52"]), map[string]string{"Device:dev-x52": "policyDeploymentScope"})
	eq(t, dsts(g.Deps["Policy:pg-avp"]), map[string]string{"Device:dev-x52": "policyDeploymentScope"})
	var ps []string
	for _, x := range g.MigrationSet([]string{"Device:dev-1"}) {
		if x.Type == "Policy" {
			ps = append(ps, x.ID)
		}
	}
	eq(t, ps, []string{"pg", "ugp-bt"})
}
