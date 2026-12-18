package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var (
	lastTicks     *Ticks
	lastNoBrowser bool
)

// recordServe replaces serve for one test and reports whether it was called, and with which graph.
func recordServe(t *testing.T) *[]*Graph {
	t.Helper()
	var calls []*Graph
	old := serve
	serve = func(g *Graph, ticks *Ticks, noBrowser bool, stdout io.Writer) error {
		calls = append(calls, g)
		lastTicks, lastNoBrowser = ticks, noBrowser
		return nil
	}
	t.Cleanup(func() { serve = old })
	return &calls
}

// runMain agrees to the disclaimer, unless the test has set stdin itself.
func runMain(args ...string) (int, string, string) {
	if stdin == io.Reader(os.Stdin) {
		stdin = strings.NewReader("yes\n")
		defer func() { stdin = os.Stdin }()
	}
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func snapshotWith(t *testing.T, key, js string) string {
	t.Helper()
	s := loadFixture(t)
	v, err := Decode([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if key == "complete" {
		s.Complete = v.(Obj)
	} else {
		s.Tables[key] = v
	}
	p := filepath.Join(t.TempDir(), "edited.json")
	os.WriteFile(p, s.JSON(), 0o600)
	return p
}

func failsCleanly(t *testing.T, args ...string) string {
	t.Helper()
	calls := recordServe(t)
	code, _, errText := runMain(args...)
	if code != 1 || !strings.HasPrefix(errText, "lens-dump:") || strings.Count(errText, "\n") != 1 {
		t.Fatalf("code %d, stderr %q", code, errText)
	}
	if len(*calls) != 0 {
		t.Fatal("served after an error")
	}
	return errText
}

// Release builds set version from the tag (build.sh, -X main.version=...).
func TestVersionFlagPrintsTheVersionAndStops(t *testing.T) {
	recordServe(t)
	old := version
	version = "v9.9.9"
	t.Cleanup(func() { version = old })
	code, out, e := runMain("--version")
	if code != 0 || out != "lens-dump v9.9.9\n" || e != "" {
		t.Fatalf("%d %q %q", code, out, e)
	}
}

func TestEveryFlagIsExplainedInHelp(t *testing.T) {
	code, out, _ := runMain("--help")
	eq(t, code, 0)
	text := strings.Join(strings.Fields(out), " ")
	for _, phrase := range []string{"kept in memory only", "instead of fetching", "whole inventory", "marking devices incomplete", "print the URL only", "print the version"} {
		if !strings.Contains(text, phrase) {
			t.Error("help lacks", phrase)
		}
	}
}

func TestUnknownFlagsAndArgumentsAreRefused(t *testing.T) {
	for _, args := range [][]string{{"--nope"}, {"a.json", "b.json"}, {fixturePath, "--snapshot", fixturePath}} {
		calls := recordServe(t)
		if code, _, errText := runMain(args...); code != 2 || !strings.HasPrefix(errText, "lens-dump: ") || len(*calls) != 0 {
			t.Errorf("%v: %d %q", args, code, errText)
		}
	}
}

func TestASnapshotThatCannotBeGraphedExits1Cleanly(t *testing.T) {
	for js, want := range map[string]string{"5": "not a list", "[5]": "not an object"} {
		key := "sites"
		if js == "[5]" {
			key = "rooms"
		}
		if e := failsCleanly(t, "--snapshot", snapshotWith(t, key, js)); !strings.Contains(e, "cannot be graphed") || !strings.Contains(e, want) {
			t.Error(e)
		}
	}
	e := failsCleanly(t, "--snapshot", snapshotWith(t, "devices", `[{"id": "d", "lensTags": [{}]}]`))
	if !strings.Contains(e, "cannot be graphed") || !strings.Contains(e, "no id") {
		t.Error(e)
	}
	c := loadFixture(t).Complete
	c = append(c, Field{"bogus", true})
	e = failsCleanly(t, "--snapshot", snapshotWith(t, "complete", string(EncodePython(c))))
	if !strings.Contains(e, "complete") {
		t.Error(e)
	}
}

func TestBadInputFilesExit1Cleanly(t *testing.T) {
	dir := t.TempDir()
	failsCleanly(t, "--snapshot", filepath.Join(dir, "nope.json"))
	junk := filepath.Join(dir, "junk.json")
	os.WriteFile(junk, []byte("not json"), 0o600)
	failsCleanly(t, "--snapshot", junk)
	eq(t, failsCleanlyCode(t, 2, "--config", "x.toml"), true) // the flag is gone: credentials are typed at start
}

func TestAGoodSnapshotServes(t *testing.T) {
	calls := recordServe(t)
	code, _, errText := runMain("--snapshot", fixturePath)
	if code != 0 || errText != "" || len(*calls) != 1 || (*calls)[0].Records["Site:site-a"] == nil {
		t.Fatal(code, errText, *calls)
	}
}

func TestSaveSnapshotWritesAFileThatLoadsBack(t *testing.T) {
	recordServe(t)
	out := filepath.Join(t.TempDir(), "out.snapshot.json")
	if code, _, e := runMain("--snapshot", fixturePath, "--save-snapshot", out); code != 0 {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(out)
	eq(t, string(b), string(loadFixture(t).JSON()))
}

func TestSavedSnapshotIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits")
	}
	recordServe(t)
	out := filepath.Join(t.TempDir(), "out.snapshot.json")
	os.WriteFile(out, []byte("old"), 0o644) // an existing, readable file is made private too
	if code, _, e := runMain("--snapshot", fixturePath, "--save-snapshot", out); code != 0 {
		t.Fatal(e)
	}
	st, _ := os.Stat(out)
	eq(t, st.Mode().Perm(), os.FileMode(0o600))
}

func TestABrowserThatWillNotOpenIsNotAnError(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := openBrowser
	openBrowser = func(url string) error { l.Close(); return errors.New("no browser here") }
	t.Cleanup(func() { openBrowser = old })
	var out bytes.Buffer
	err = serveOn(l, fixtureGraph(t), nil, false, &out)
	if !errors.Is(err, net.ErrClosed) {
		t.Fatal("serve ended with", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "lens-dump: serving on http://127.0.0.1:") ||
		!strings.Contains(lines[1], "no browser here") {
		t.Fatalf("%q", out.String())
	}
}

func TestNoBrowserOnlyPrintsTheURL(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	old := openBrowser
	openBrowser = func(string) error { t.Error("browser opened"); return nil }
	t.Cleanup(func() { openBrowser = old })
	l.Close()
	var out bytes.Buffer
	serveOn(l, fixtureGraph(t), nil, true, &out)
	if !strings.Contains(out.String(), "(Ctrl+C to stop)") {
		t.Fatal(out.String())
	}
}

func TestADroppedFileOpensAsASnapshot(t *testing.T) {
	calls := recordServe(t)
	if code, _, e := runMain(fixturePath); code != 0 || len(*calls) != 1 {
		t.Fatal(code, e)
	}
	if code, _, e := runMain(fixturePath, "--no-browser"); code != 0 || !lastNoBrowser { // flags may follow the file
		t.Fatal(code, e)
	}
}

func TestHelpNamesTheTicksFile(t *testing.T) {
	_, out, _ := runMain("--help")
	if !strings.Contains(strings.Join(strings.Fields(out), " "), "ticks file") {
		t.Fatal(out)
	}
}

func TestTicksGoIntoTheOpenedSnapshotByDefault(t *testing.T) {
	recordServe(t)
	p := fixtureCopy(t)
	if code, _, e := runMain("--snapshot", p); code != 0 {
		t.Fatal(e)
	}
	eq(t, lastTicks.State().Path, p)
	if err := lastTicks.Set("Device:dev-1", true); err != nil {
		t.Fatal(err)
	}
	if code, _, e := runMain(p); code != 0 { // reopened by drop: the ticks are back
		t.Fatal(e)
	}
	eq(t, lastTicks.State().Selected, []string{"Device:dev-1"})
}

func TestMigrationFlagWins(t *testing.T) {
	recordServe(t)
	m := filepath.Join(t.TempDir(), "m.json")
	if code, _, e := runMain("--snapshot", fixtureCopy(t), "--migration", m); code != 0 {
		t.Fatal(e)
	}
	eq(t, lastTicks.State().Path, m)
}

func TestLiveRunTicksGoBesideTheExe(t *testing.T) {
	eq(t, defaultMigrationPath(filepath.Join("C:", "tools", "lens-dump.exe"), nil), filepath.Join("C:", "tools", "migration.json"))
	eq(t, defaultMigrationPath("", errors.New("x")), "migration.json")
}

func TestAnInvalidTicksFileIsSaidAndServingGoesOn(t *testing.T) {
	calls := recordServe(t)
	m := filepath.Join(t.TempDir(), "m.json")
	os.WriteFile(m, []byte("junk"), 0o600)
	if code, out, e := runMain("--snapshot", fixturePath, "--migration", m); code != 0 || len(*calls) != 1 || !strings.Contains(out, "not a lens-dump ticks file") {
		t.Fatal(code, out, e)
	}
	b, _ := os.ReadFile(m)
	eq(t, string(b), "junk")
}

func TestABlockedTicksFileIsSaidAndServingGoesOn(t *testing.T) {
	calls := recordServe(t)
	m := filepath.Join(t.TempDir(), "m.json")
	os.WriteFile(m, []byte(`{"tenant": {"id": "other"}, "selected": []}`), 0o600)
	code, out, _ := runMain("--snapshot", fixturePath, "--migration", m)
	if code != 0 || len(*calls) != 1 || !strings.Contains(out, "belongs to tenant other") {
		t.Fatal(code, out)
	}
}

func failsCleanlyCode(t *testing.T, want int, args ...string) bool {
	t.Helper()
	calls := recordServe(t)
	code, _, errText := runMain(args...)
	return code == want && strings.HasPrefix(errText, "lens-dump: ") && len(*calls) == 0
}

func TestASavedCopyKeepsTheTicksFromNowOn(t *testing.T) {
	recordServe(t)
	a := fixtureCopy(t)
	runMain(a)
	lastTicks.Set("Device:dev-1", true)
	b := filepath.Join(t.TempDir(), "b.snapshot.json")
	if code, _, e := runMain(a, "--save-snapshot", b); code != 0 {
		t.Fatal(e)
	}
	eq(t, lastTicks.State().Path, b)
	lastTicks.Set("Tag:tag-fin", true)
	eq(t, savedSelected(t, b), []string{"Device:dev-1", "Tag:tag-fin"})
	eq(t, savedSelected(t, a), []string{"Device:dev-1"})
}

// --insecure says what it gives up before the credentials are asked for.
func TestInsecureWarnsBeforeAskingForCredentials(t *testing.T) {
	recordServe(t)
	old := stdin
	stdin = strings.NewReader("yes\n")
	t.Cleanup(func() { stdin = old })
	_, out, _ := runMain("--insecure")
	w := strings.Index(out, "TLS certificates are not checked")
	if w < 0 || w > strings.Index(out, "Tenant ID") {
		t.Fatalf("%q", out)
	}
	stdin = strings.NewReader("yes\n")
	if _, out, _ = runMain("--insecure", fixturePath); strings.Contains(out, "not checked") { // a snapshot sends nothing
		t.Fatalf("%q", out)
	}
	_, help, _ := runMain("--help")
	if !strings.Contains(help, "-insecure") {
		t.Fatal(help)
	}
}

func TestInsecureReachesTheClient(t *testing.T) {
	recordServe(t)
	oldIn, oldClient := stdin, newClient
	t.Cleanup(func() { stdin, newClient = oldIn, oldClient })
	for _, insecure := range []bool{false, true} {
		srv := httptest.NewServer(lens(nil)) // a fresh one: each serves its pages once
		t.Cleanup(srv.Close)
		stdin = strings.NewReader("yes\nt\nclient-id\nclient-secret\n")
		var got Config
		newClient = func(cfg Config) *Client {
			got = cfg
			c := NewClient(cfg)
			c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
			return c
		}
		args := []string{"--migration", t.TempDir() + "/m.json"}
		if insecure {
			args = append(args, "--insecure")
		}
		if code, _, e := runMain(args...); code != 0 {
			t.Fatal(e)
		}
		eq(t, got.Insecure, insecure)
	}
}

// A live fetch that fails writes its request log beside the program and says so; one that works writes none.
func TestAFailedFetchWritesTheRequestLog(t *testing.T) {
	recordServe(t)
	dir := t.TempDir()
	oldIn, oldClient, oldExe := stdin, newClient, exePath
	t.Cleanup(func() { stdin, newClient, exePath = oldIn, oldClient, oldExe })
	exePath = func() (string, error) { return filepath.Join(dir, "lens-dump.exe"), nil }
	logPath := filepath.Join(dir, "lens-dump-error.log")
	for _, broken := range []bool{false, true} {
		f := lens(nil)
		if broken {
			f.nullTenant = true
		}
		srv := httptest.NewServer(f)
		t.Cleanup(srv.Close)
		newClient = func(cfg Config) *Client {
			c := NewClient(cfg)
			c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
			return c
		}
		stdin = strings.NewReader("yes\nt\nclient-id\nclient-secret\n")
		code, out, _ := runMain("--migration", filepath.Join(dir, "m.json"))
		b, err := os.ReadFile(logPath)
		if !broken {
			if code != 0 || err == nil {
				t.Fatal("a working fetch wrote a log", code)
			}
			continue
		}
		if code != 1 || err != nil || !strings.Contains(string(b), "tenant") || !strings.Contains(out, logPath) {
			t.Fatalf("%d %v %q", code, err, out)
		}
	}
}
