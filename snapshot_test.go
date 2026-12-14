package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixturePath = "testdata/fixture_snapshot.json"

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func loadFixture(t *testing.T) *Snapshot {
	t.Helper()
	s, err := LoadSnapshot(readFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoadSnapshotRejectsWrongTopLevel(t *testing.T) {
	fx := strings.TrimSuffix(strings.TrimSpace(string(readFixture(t))), "}") + `, "extra": 1}`
	for _, in := range []string{"not json", "[]", `{"tenant": {}}`, fx} {
		_, err := LoadSnapshot([]byte(in))
		var ae *ApiError
		if !errors.As(err, &ae) || !strings.HasPrefix(ae.Msg, "not a lens-dump snapshot: ") {
			t.Errorf("%.30q: got %v", in, err)
		}
	}
}

// The fixture is a snapshot as the tool writes it, plus a final newline (it was made by the old Python version,
// so this also keeps old snapshot files readable and rewritten unchanged).
func TestFixtureSnapshotBytesAreGolden(t *testing.T) {
	want := strings.TrimSuffix(string(readFixture(t)), "\n")
	if got := string(loadFixture(t).JSON()); got != want {
		t.Fatal("snapshot bytes differ from the committed fixture")
	}
}

// Snapshots saved before resource files were fetched still open; their resource files are unknown, not none.
func TestASnapshotWithoutResourceFilesStillOpens(t *testing.T) {
	v, _ := Decode(readFixture(t))
	var old Obj
	for _, f := range v.(Obj) {
		if f.Key == "complete" {
			var c Obj
			for _, cf := range f.Val.(Obj) {
				if cf.Key != "resource_files" {
					c = append(c, cf)
				}
			}
			f.Val = c
		}
		if f.Key != "resource_files" {
			old = append(old, f)
		}
	}
	s, err := LoadSnapshot(EncodePython(old))
	if err != nil {
		t.Fatal(err)
	}
	g, err := BuildGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	if !g.IncompleteTypes()["ResourceFile"] || g.Counts()["ResourceFile"] != 0 {
		t.Fatal(g.IncompleteTypes(), g.Counts())
	}
}

// A snapshot saved by the build that kept every setting value is cleaned when opened: the page, the ticks saved
// into it and Export never carry such a value on.
func TestOpeningASnapshotDropsPolicySettingValues(t *testing.T) {
	s := loadFixture(t)
	s.Tables["policies"] = jsonRows(t, `[{"policyId": "p1", "configurationAttributes": [
		{"name": "reg.1.auth.password", "currentValue": "hunter2"}, {"name": "bg", "currentValue": "/x/wallpaper.png"}]}]`)
	back, err := LoadSnapshot(s.JSON())
	if err != nil {
		t.Fatal(err)
	}
	js := string(back.JSON())
	if strings.Contains(js, "hunter2") || strings.Contains(js, "null") && strings.Contains(js, `"currentValue": null`) ||
		!strings.Contains(js, `"currentValue": "wallpaper.png"`) {
		t.Fatal(js)
	}
}

// A snapshot saved by a version that read users (up to v1.2.0) opens without them: no user, device's user or
// uploader reaches the page, an export or a copy, nor a tick on a user, nor a name kept in the ticks section.
func TestOpeningAnOlderSnapshotDropsItsUsers(t *testing.T) {
	old := string(readFixture(t))
	for _, r := range [][2]string{
		{`"deviceCount": 7`, `"deviceCount": 7, "memberCount": 3`},
		{`"user_groups": [`, `"users": [{"user_id": "user-1", "name": "Ada", "email": "ada@example.invalid", "groups": [{"id": "ugrp-1"}]}], "user_groups": [`},
		{`"hardwareModel": "BT700",`, `"hardwareModel": "BT700", "user": {"id": "user-1"},`},
		{`"fileSize": 24360,`, `"fileSize": 24360, "uploadedBy": "user-1",`},
		{`"user_groups": false`, `"users": false, "user_groups": false`},
		{"\n  }\n}\n", `}, "migration": {"tenant": {"id": "tenant-1", "name": "Fixture Tenant"}, "selected": ["User:user-1", "Tag:tag-fin"],
			"included": [{"key": "User:user-1", "name": "Ada", "why": "selected"}, {"key": "UserGroup:ugrp-1", "name": "Admins", "why": "needed by Ada"}]}}`},
	} {
		if strings.Count(old, r[0]) != 1 {
			t.Fatalf("%d times: %s", strings.Count(old, r[0]), r[0])
		}
		old = strings.Replace(old, r[0], r[1], 1)
	}
	path := filepath.Join(t.TempDir(), "old.snapshot.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSnapshot([]byte(old))
	if err != nil {
		t.Fatal(err)
	}
	g := mustGraph(t, s)
	ticks := OpenTicks(g, s, path, true)
	eq(t, ticks.State().Blocked, "")
	eq(t, ticks.State().Selected, []string{"Tag:tag-fin"})
	clean := func(what, js string) {
		t.Helper()
		for _, bad := range []string{`"Ada"`, "by Ada", "ada@", "user-1", "uploadedBy", `"users"`, "memberCount", "User:"} {
			if strings.Contains(js, bad) {
				t.Errorf("%s still holds %q", what, bad)
			}
		}
	}
	clean("a copy", string(s.JSON()))
	clean("the export", string(ticks.Export()))
	if err := ticks.Set("Tag:tag-mtr", true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	clean("the file after a tick", string(b))
	if _, err := LoadSnapshot(b); err != nil {
		t.Fatal(err)
	}
}

// A migration.json of an older version may tick users too.
func TestTicksOnUsersAreDropped(t *testing.T) {
	v, _ := Decode([]byte(`{"tenant": {"id": "t"}, "selected": ["User:u1", "UserGroup:g1", "Device:d1"]}`))
	_, sel, err := ParseTicks(v)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, sel, []string{"UserGroup:g1", "Device:d1"})
}
