package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"golang.org/x/term"
)

// Config is the three credentials of a live run, typed at start and kept in memory only.
type Config struct {
	ClientID, ClientSecret, TenantID string
	Insecure                         bool // --insecure: TLS certificates are not checked
}

// asker reads one answer per prompt; hidden answers are not shown.
type asker interface {
	ask(prompt string, hidden bool) (string, error)
	say(msg string)
}

// The disclaimer, as README.de.md and README.md carry it (a test compares them), wrapped for a console.
const (
	disclaimerDE = `Dieses Projekt steht in keiner Verbindung zu HP Inc., Poly oder deren
Tochtergesellschaften und wird von diesen weder unterstützt noch gebilligt. Es
ist ein unabhängiges, inoffizielles Beispiel, das die Nutzung der HP Poly Lens
API anhand eines konkreten Anwendungsfalls (GraphQL API Access)
veranschaulicht.`
	disclaimerEN = `This project is not affiliated with HP Inc., Poly or any of their subsidiaries,
and is neither supported nor endorsed by them. It is an independent, unofficial
example that illustrates the use of the HP Poly Lens API with a concrete use
case (GraphQL API Access).`
)

// askConsent shows the disclaimer and returns nil only after a yes. A no or the end of input is an error;
// anything else is asked again. Nothing is remembered: every start asks.
func askConsent(a asker) error {
	a.say("lens-dump " + version + " - www.vonjunge.dev\n\n" + disclaimerDE + "\n\n" + disclaimerEN + "\n")
	for {
		v, err := a.ask("Einverstanden? / Do you agree? (yes/no): ", false)
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "y", "yes", "j", "ja":
			a.say("")
			return nil
		case "n", "no", "nein":
			return errNoConsent
		}
		if err != nil {
			a.say("") // the error starts on its own line
			return errNoConsent
		}
	}
}

var errNoConsent = errors.New("the disclaimer was not accepted")

// askCredentials asks for the tenant id, client id and client secret. Values are trimmed (a pasted value may
// carry spaces or a newline); an empty one is asked again; end of input is a "no … given" error.
func askCredentials(a asker) (Config, error) {
	get := func(prompt, what string, hidden bool) (string, error) {
		for {
			v, err := a.ask(prompt+": ", hidden)
			if v = strings.TrimSpace(v); v != "" {
				return v, nil // a last line without a newline still counts
			}
			if err != nil {
				a.say("") // the error starts on its own line
				return "", fmt.Errorf("no %s given", what)
			}
			a.say("(required)")
		}
	}
	var c Config
	var err error
	if c.TenantID, err = get("Tenant ID", "tenant ID", false); err != nil {
		return Config{}, err
	}
	if c.ClientID, err = get("Client ID", "client ID", false); err != nil {
		return Config{}, err
	}
	if c.ClientSecret, err = get("Client secret", "client secret", true); err != nil {
		return Config{}, err
	}
	return c, nil
}

// lineAsker reads lines: from a pipe, or from the Windows console, whose line reads echo only while a read is
// running; there hidden reads the secret without echo.
type lineAsker struct {
	r      *bufio.Reader
	out    io.Writer
	hidden func() (string, error)
}

func (a lineAsker) ask(prompt string, hidden bool) (string, error) {
	fmt.Fprint(a.out, prompt)
	if hidden && a.hidden != nil {
		v, err := a.hidden()
		fmt.Fprintln(a.out) // the hidden input left the cursor on the prompt line
		return v, err
	}
	return a.r.ReadString('\n')
}

func (a lineAsker) say(msg string) { fmt.Fprintln(a.out, msg) }

// termAsker edits lines itself on a raw-mode terminal, so nothing typed or pasted ahead of the secret prompt is
// echoed by the terminal, and Ctrl+C / Ctrl+D end the prompt cleanly with the terminal restored.
type termAsker struct{ t *term.Terminal }

func (a termAsker) ask(prompt string, hidden bool) (string, error) {
	if hidden {
		return a.t.ReadPassword(prompt)
	}
	a.t.SetPrompt(prompt)
	defer a.t.SetPrompt("")
	return a.t.ReadLine()
}

func (a termAsker) say(msg string) { fmt.Fprintln(a.t, msg) }

var goos = runtime.GOOS // replaced by tests

// openAsker picks how to ask on in/out; restore undoes any terminal mode change and is always safe to call.
// secret: the client secret will be asked for, so say when it cannot be hidden.
var openAsker = func(in io.Reader, out io.Writer, secret bool) (asker, func()) {
	plain := lineAsker{r: bufio.NewReader(in), out: out}
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		if secret && goos == "windows" { // Git Bash (mintty) or an IDE run window: a pipe, so nothing can hide the input
			fmt.Fprintln(out, "Note: this window is not a console, so the client secret will show as you type it.\n"+
				"To hide it, double-click the exe, run it from cmd or PowerShell, or in Git Bash use: winpty lens-dump.exe")
		}
		return plain, func() {}
	}
	fd := int(f.Fd())
	if goos == "windows" {
		plain.hidden = func() (string, error) { b, err := term.ReadPassword(fd); return string(b), err }
		return plain, func() {}
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		plain.hidden = func() (string, error) { b, err := term.ReadPassword(fd); return string(b), err }
		return plain, func() {}
	}
	return termAsker{term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{f, out}, "")}, func() { term.Restore(fd, state) }
}
