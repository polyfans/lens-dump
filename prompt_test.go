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

func withStdin(t *testing.T, in string) {
	t.Helper()
	old := stdin
	stdin = strings.NewReader(in)
	t.Cleanup(func() { stdin = old })
}

func TestASnapshotRunAsksForNoCredentials(t *testing.T) {
	recordServe(t)
	old := goos
	goos = "windows" // a dropped file in a window that is no console: no word about the secret either
	t.Cleanup(func() { goos = old })
	if code, out, e := runMain(fixturePath); code != 0 || strings.Contains(out, "Tenant ID") || strings.Contains(out, "secret") {
		t.Fatal(code, out, e)
	}
}

func words(s string) string { return strings.Join(strings.Fields(s), " ") }

// Every start shows the disclaimer and goes on only after a yes: nothing is opened, fetched or served before.
func TestNothingHappensWithoutConsent(t *testing.T) {
	oldClient := newClient
	newClient = func(Config) *Client { t.Error("fetched without consent"); return nil }
	t.Cleanup(func() { newClient = oldClient })
	for _, in := range []string{"", "\n", "no\n", "Nein\nyes\n", "t\nc\ns\n"} {
		for _, args := range [][]string{{fixturePath}, {"nope.json"}, {}} {
			calls := recordServe(t)
			withStdin(t, in)
			code, out, e := runMain(args...)
			if code != 1 || e != "lens-dump: the disclaimer was not accepted\n" || len(*calls) != 0 {
				t.Errorf("%q %v: %d %q", in, args, code, e)
			}
			if !strings.Contains(words(out), words(disclaimerDE)) || !strings.Contains(words(out), words(disclaimerEN)) || !strings.Contains(out, "www.vonjunge.dev") {
				t.Errorf("%q", out)
			}
			if strings.Contains(out, "Tenant ID") {
				t.Errorf("%q %v: asked for credentials", in, args)
			}
		}
	}
}

func TestConsentIsAYesInEitherLanguage(t *testing.T) {
	for _, in := range []string{"yes\n", "y\n", " YES \r\n", "ja\n", "J\n", "\nwhat?\nyes\n", "yes"} {
		calls := recordServe(t)
		withStdin(t, in)
		if code, _, e := runMain(fixturePath); code != 0 || len(*calls) != 1 {
			t.Errorf("%q: %d %q", in, code, e)
		}
	}
}

// --help and --version only print: no consent needed.
func TestHelpAndVersionDoNotAskForConsent(t *testing.T) {
	withStdin(t, "")
	for _, arg := range []string{"--help", "--version"} {
		if code, out, _ := runMain(arg); code != 0 || strings.Contains(out, "HP Inc.") {
			t.Errorf("%s: %d %q", arg, code, out)
		}
	}
}

func TestBothReadmesCarryTheDisclaimerAndTheSite(t *testing.T) {
	for file, text := range map[string]string{"README.md": disclaimerEN, "README.de.md": disclaimerDE} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if s := words(string(b)); !strings.Contains(s, words(text)) || !strings.Contains(s, "https://www.vonjunge.dev") {
			t.Errorf("%s lacks the disclaimer or the site", file)
		}
	}
}

func TestALiveRunPromptsThenFetches(t *testing.T) {
	calls := recordServe(t)
	srv := httptest.NewServer(lens(nil))
	t.Cleanup(srv.Close)
	oldIn, oldClient := stdin, newClient
	stdin = strings.NewReader("yes\nt\nthe-client-id\nsupersecret\n") // not a terminal: plain lines
	var got Config
	newClient = func(cfg Config) *Client {
		got = cfg
		c := NewClient(cfg)
		c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
		return c
	}
	t.Cleanup(func() { stdin, newClient = oldIn, oldClient })
	code, out, e := runMain("--migration", t.TempDir()+"/m.json")
	if code != 0 || len(*calls) != 1 || !strings.Contains(out, "Tenant ID: ") || strings.Contains(out, "supersecret") {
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
	stdin = strings.NewReader("yes\nt\nc\ns\n")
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
		openAsker(strings.NewReader(""), &out, true)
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
