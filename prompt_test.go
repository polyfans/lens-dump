package main

import (
	"bufio"
	"bytes"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/term"
)

func ask(t *testing.T, in string, secret func() (string, error)) (Config, string, error) {
	t.Helper()
	var out bytes.Buffer
	c, err := askCredentials(lineAsker{r: bufio.NewReader(strings.NewReader(in)), out: &out, hidden: secret})
	return c, out.String(), err
}

func TestPromptReadsTheThreeValuesInOrder(t *testing.T) {
	c, out, err := ask(t, "t1\nc1\ns1\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, c, Config{ClientID: "c1", ClientSecret: "s1", TenantID: "t1"})
	eq(t, out, "Tenant ID: Client ID: Client secret: ")
}

func TestPromptTrimsAndAsksAgainForEmpty(t *testing.T) {
	c, out, err := ask(t, "  t1 \n\n c1\r\n s1 \n", nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, c, Config{ClientID: "c1", ClientSecret: "s1", TenantID: "t1"})
	eq(t, strings.Count(out, "(required)"), 1)
}

func TestPromptUsesTheHiddenReaderForTheSecret(t *testing.T) {
	c, out, err := ask(t, "t1\nc1\n", func() (string, error) { return " s1\n", nil })
	if err != nil {
		t.Fatal(err)
	}
	eq(t, c.ClientSecret, "s1")
	eq(t, out, "Tenant ID: Client ID: Client secret: \n")
}

func TestPromptNeverPrintsTheSecret(t *testing.T) {
	for _, secret := range []func() (string, error){nil, func() (string, error) { return "s1", nil }} {
		_, out, _ := ask(t, "t1\nc1\ns1\n", secret)
		if strings.Contains(out, "s1") {
			t.Fatal(out)
		}
	}
}

func TestPromptStopsCleanlyAtEndOfInput(t *testing.T) {
	for in, want := range map[string]string{"": "no tenant ID given", "t1\n": "no client ID given", "t1\nc1\n": "no client secret given", "t1\nc1": "no client secret given"} {
		if _, _, err := ask(t, in, nil); err == nil || err.Error() != want {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, out, _ := ask(t, "", nil); !strings.HasSuffix(out, ": \n") { // the error starts on its own line
		t.Errorf("%q", out)
	}
	if _, _, err := ask(t, "t1\nc1\n", func() (string, error) { return "", io.EOF }); err == nil || err.Error() != "no client secret given" {
		t.Error(err)
	}
}

type failReader struct{ t *testing.T }

func (f failReader) Read([]byte) (int, error) {
	f.t.Error("a snapshot run read stdin")
	return 0, io.EOF
}

func TestASnapshotRunNeverPrompts(t *testing.T) {
	recordServe(t)
	old := stdin
	stdin = failReader{t}
	t.Cleanup(func() { stdin = old })
	if code, out, e := runMain(fixturePath); code != 0 || strings.Contains(out, "Tenant ID") {
		t.Fatal(code, out, e)
	}
}

func TestALiveRunPromptsThenFetches(t *testing.T) {
	calls := recordServe(t)
	srv := httptest.NewServer(lens(nil))
	t.Cleanup(srv.Close)
	oldIn, oldClient := stdin, newClient
	stdin = strings.NewReader("t\nthe-client-id\nsupersecret\n") // not a terminal: plain lines
	var got Config
	newClient = func(cfg Config) *Client {
		got = cfg
		c := NewClient(cfg)
		c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
		return c
	}
	t.Cleanup(func() { stdin, newClient = oldIn, oldClient })
	code, out, e := runMain("--migration", t.TempDir()+"/m.json")
	if code != 0 || len(*calls) != 1 || !strings.HasPrefix(out, "Tenant ID: ") || strings.Contains(out, "supersecret") {
		t.Fatal(code, out, e)
	}
	eq(t, got, Config{ClientID: "the-client-id", ClientSecret: "supersecret", TenantID: "t"})
}

// A live run that saves a snapshot keeps its ticks in it, starting from those in migration.json beside the exe.
func TestALiveRunWithSaveSnapshotKeepsTheTicksInIt(t *testing.T) {
	recordServe(t)
	srv := httptest.NewServer(lens(nil))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "migration.json"), []byte(`{"tenant": {"id": "t"}, "selected": ["Device:dev-1"]}`), 0o600)
	oldIn, oldClient, oldExe := stdin, newClient, exePath
	stdin = strings.NewReader("t\nc\ns\n")
	newClient = func(cfg Config) *Client {
		c := NewClient(cfg)
		c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
		return c
	}
	exePath = func() (string, error) { return filepath.Join(dir, "lens-dump.exe"), nil }
	t.Cleanup(func() { stdin, newClient, exePath = oldIn, oldClient, oldExe })
	p := filepath.Join(dir, "x.snapshot.json")
	if code, _, e := runMain("--save-snapshot", p); code != 0 {
		t.Fatal(e)
	}
	eq(t, lastTicks.State().Path, p)
	eq(t, savedSelected(t, p), []string{"Device:dev-1"})
}

// Git Bash (mintty) and IDE run windows are pipes, not consoles: the secret cannot be hidden there, so say so.
func TestNotAConsoleOnWindowsSaysTheSecretShows(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	for os, want := range map[string]bool{"windows": true, "linux": false} {
		goos = os
		var out bytes.Buffer
		openAsker(strings.NewReader(""), &out)
		eq(t, strings.Contains(out.String(), "winpty"), want)
	}
}

// rawTerm is what a raw-mode terminal looks like to term.Terminal: keystrokes in, everything drawn out.
type rawTerm struct {
	io.Reader
	out bytes.Buffer
}

func (r *rawTerm) Write(p []byte) (int, error) { return r.out.Write(p) }

func askRaw(keys string) (Config, string, error) {
	rt := &rawTerm{Reader: strings.NewReader(keys)}
	c, err := askCredentials(termAsker{term.NewTerminal(rt, "")})
	return c, rt.out.String(), err
}

// On a unix terminal the prompt runs in raw mode: the line editor echoes the IDs itself and never the secret,
// even when all three lines are pasted at once before the secret prompt is shown.
func TestATerminalNeverShowsAPastedSecret(t *testing.T) {
	c, out, err := askRaw("t1\r c1 \rs3cr3t\r")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, c, Config{ClientID: "c1", ClientSecret: "s3cr3t", TenantID: "t1"})
	if strings.Contains(out, "s3cr3t") || !strings.Contains(out, "Tenant ID: t1") || !strings.Contains(out, "Client secret: ") {
		t.Fatalf("%q", out)
	}
}

func TestCtrlCAndCtrlDEndATerminalPromptCleanly(t *testing.T) {
	for keys, want := range map[string]string{"\x04": "no tenant ID given", "t1\rc1\r\x03": "no client secret given", "t1\r\x03": "no client ID given"} {
		if _, _, err := askRaw(keys); err == nil || err.Error() != want {
			t.Errorf("%q: %v", keys, err)
		}
	}
}
