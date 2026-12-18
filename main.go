// lens-dump: load or fetch one Poly Lens tenant's records and serve the read-only dependency browser locally.
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// version is set by build.sh from the git tag (-ldflags "-X main.version=v1.2.3").
var version = "dev"

func main() {
	code := run(os.Args[1:], os.Stdout, os.Stderr)
	if code != 0 && runtime.GOOS == "windows" {
		// A double-clicked exe's console closes on exit: keep the error readable.
		fmt.Println("Press Enter to close this window.")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
	os.Exit(code)
}

// defaultMigrationPath is migration.json beside the executable, where a live run keeps its ticks.
func defaultMigrationPath(exe string, err error) string {
	if err != nil {
		return "migration.json"
	}
	return filepath.Join(filepath.Dir(exe), "migration.json")
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lens-dump", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	snapshot := fs.String("snapshot", "", "load this snapshot file instead of fetching; needs no credentials and makes no request")
	saveSnapshot := fs.String("save-snapshot", "",
		"write the snapshot to this file (created readable by you only); it holds the tenant's whole inventory, and the ticks from then on")
	allowMismatch := fs.Bool("allow-count-mismatch", false,
		"carry on when tenant.deviceCount differs from deviceSearch's totalCount (or the latter is null), marking devices incomplete with '?' instead of aborting")
	insecure := fs.Bool("insecure", false,
		"do not check TLS certificates: only for a network that inspects TLS, which can then read the client secret and all data")
	noBrowser := fs.Bool("no-browser", false, "do not open a browser: print the URL only")
	showVersion := fs.Bool("version", false, "print the version and exit")
	migration := fs.String("migration", "",
		"ticks file for the migration list; by default the saved or opened snapshot file, else migration.json beside the executable")
	// Flags may come before or after a file name: parse, take one positional, parse the rest.
	var files []string
	err := fs.Parse(args)
	for err == nil && fs.NArg() > 0 {
		files = append(files, fs.Arg(0))
		err = fs.Parse(fs.Args()[1:])
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Usage: lens-dump [flags] [snapshot file]\n\nRead-only Poly Lens dependency browser, served on 127.0.0.1 and opened in your browser.\nIt shows a disclaimer first and goes on only if you agree (yes).\nWithout a snapshot file it asks for the tenant ID, client ID and client secret; they are kept in memory only.\n\nFlags (one dash or two):")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		fmt.Fprintf(stderr, "lens-dump: %v (see --help)\n", err)
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "lens-dump", version)
		return 0
	}
	// One file name is a snapshot to open: that is how Windows passes a file dropped on the exe.
	switch {
	case len(files) > 1:
		fmt.Fprintf(stderr, "lens-dump: one snapshot file at most, got %q (see --help)\n", files)
		return 2
	case len(files) == 1 && *snapshot != "":
		fmt.Fprintf(stderr, "lens-dump: give the snapshot either as a file name or with --snapshot, not both (see --help)\n")
		return 2
	case len(files) == 1:
		*snapshot = files[0]
	}
	fail := func(err error) int { fmt.Fprintf(stderr, "lens-dump: %v\n", err); return 1 }
	// One asker for both questions: piped input is buffered, so a second one would miss lines.
	a, restore := openAsker(stdin, stdout, *snapshot == "")
	err = askConsent(a)
	cfg := Config{Insecure: *insecure}
	if err == nil && *snapshot == "" && *insecure {
		a.say("WARNING: --insecure: TLS certificates are not checked. Whoever sits on the network path can read\n" +
			"the client secret and every record. Use it only on a network whose TLS inspection you trust.\n")
	}
	if err == nil && *snapshot == "" {
		// Typed each time, kept in memory only: nothing on disk holds the credentials.
		cfg, err = askCredentials(a)
		cfg.Insecure = *insecure
	}
	restore()
	if err != nil {
		return fail(err)
	}
	var snap *Snapshot
	if *snapshot != "" {
		data, err := os.ReadFile(*snapshot)
		if err != nil {
			return fail(err)
		}
		if snap, err = LoadSnapshot(data); err != nil {
			return fail(err)
		}
	} else {
		progress := func(stage string, done int, total any) {
			t := "?"
			if total != nil {
				t = fmt.Sprint(total)
			}
			fmt.Fprintf(stdout, "%s %d/%s\n", stage, done, t)
		}
		c := newClient(cfg)
		c.OnWait = func(wait time.Duration, why string) {
			if wait == 0 {
				fmt.Fprintf(stdout, "lens-dump: %s\n", why)
				return
			}
			fmt.Fprintf(stdout, "API rate limit reached (%s); waiting %v, then asking again\n", why, wait)
		}
		snap, err = c.FetchAll(progress, *allowMismatch)
		if err != nil || len(c.Refused) > 0 {
			// Every request and what came back, for whoever has to find out why: no credentials or tokens, and of
			// the records only the ids of devices the API refused. The API's error messages are kept as sent.
			p := filepath.Join(filepath.Dir(defaultMigrationPath(exePath())), "lens-dump-error.log")
			if werr := writeAtomic(p, []byte(strings.Join(c.Log, "\n")+"\n")); werr == nil {
				fmt.Fprintf(stdout, "lens-dump: the requests and the API's answers are logged in %s\n"+
					"(no credentials or tokens; the ids of refused devices, and the API's error messages as it sent them:\n"+
					"have a look before you send that file along)\n", p)
			}
		}
		if err != nil {
			return fail(err)
		}
	}
	if *saveSnapshot != "" {
		if err := writeAtomic(*saveSnapshot, snap.JSON()); err != nil {
			return fail(err)
		}
	}
	g, err := BuildGraph(snap)
	if err != nil {
		fmt.Fprintf(stderr, "lens-dump: snapshot cannot be graphed (%v)\n", err)
		return 1
	}
	// Ticks file: --migration if given; else the saved snapshot; else the opened snapshot itself, so a file sent to
	// someone carries its ticks and their changes; else migration.json beside the exe.
	var ticks *Ticks
	switch {
	case *migration != "":
		ticks = OpenTicks(g, snap, *migration, false)
	case *saveSnapshot != "":
		// Save as: from now on the ticks are kept in the file just written, so reopening it shows them. A copy
		// carries its ticks already; a live run takes over those in migration.json.
		ticks = OpenTicks(g, snap, *saveSnapshot, true)
		if *snapshot == "" {
			ticks.Adopt(OpenTicks(g, snap, defaultMigrationPath(exePath()), false))
		}
	case *snapshot != "":
		ticks = OpenTicks(g, snap, *snapshot, true)
	default:
		ticks = OpenTicks(g, snap, defaultMigrationPath(exePath()), false)
	}
	if b := ticks.State().Blocked; b != "" {
		fmt.Fprintln(stdout, "lens-dump: "+b)
	}
	if err := serve(g, ticks, *noBrowser, stdout); err != nil {
		return fail(err)
	}
	return 0
}

// Replaced by tests.
var (
	stdin     io.Reader = os.Stdin
	newClient           = NewClient
	exePath             = os.Executable
)

var serve = func(g *Graph, ticks *Ticks, noBrowser bool, stdout io.Writer) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	return serveOn(l, g, ticks, noBrowser, stdout)
}

// serveOn serves g on l behind a random per-run token until the process is stopped.
func serveOn(l net.Listener, g *Graph, ticks *Ticks, noBrowser bool, stdout io.Writer) error {
	b := make([]byte, 32)
	rand.Read(b)
	token := hex.EncodeToString(b)
	port := l.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d/%s/", port, token)
	fmt.Fprintf(stdout, "lens-dump: serving on %s (Ctrl+C to stop)\n", url)
	if !noBrowser {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(stdout, "lens-dump: could not open a browser (%v); open the URL above yourself\n", err)
		}
	}
	return http.Serve(l, NewHandler(g, ticks, token, port))
}

var openBrowser = func(url string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		c = exec.Command("open", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait() // reap it; a launcher that fails after starting is not our error to report
	return nil
}
