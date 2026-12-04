package main

import (
	"errors"
	"os"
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
