package main

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func proxied(f func(*url.URL) *url.URL, u *url.URL) string {
	if p := f(u); p != nil {
		return p.String()
	}
	return "direct"
}

func TestWinProxyDisabledOrEmptyIsDirect(t *testing.T) {
	u := mustURL(t, "https://login.lens.poly.com/oauth/token")
	for _, f := range []func(*url.URL) *url.URL{winProxy(0, "p:8080", ""), winProxy(1, "", "")} {
		if got := proxied(f, u); got != "direct" {
			t.Error(got)
		}
	}
}

func TestWinProxyBareHostPort(t *testing.T) {
	for _, s := range []string{"https://login.lens.poly.com/", "http://example.org/"} {
		if got := proxied(winProxy(1, "p:8080", ""), mustURL(t, s)); got != "http://p:8080" {
			t.Error(s, got)
		}
	}
}

func TestWinProxyPerSchemeEntries(t *testing.T) {
	f := winProxy(1, "http=a:1;https=b:2", "")
	if got := proxied(f, mustURL(t, "https://x.org/")); got != "http://b:2" {
		t.Error(got)
	}
	if got := proxied(f, mustURL(t, "http://x.org/")); got != "http://a:1" {
		t.Error(got)
	}
	// like Python's urllib: a per-scheme list without https= sends https direct
	if got := proxied(winProxy(1, "http=a:1", ""), mustURL(t, "https://x.org/")); got != "direct" {
		t.Error(got)
	}
}

func TestWinProxyOverrideBypasses(t *testing.T) {
	f := winProxy(1, "p:8080", "*.POLY.com;<local>")
	for s, want := range map[string]string{
		"https://login.lens.poly.com/": "direct",
		"http://intranet/":             "direct",
		"https://example.org/":         "http://p:8080",
	} {
		if got := proxied(f, mustURL(t, s)); got != want {
			t.Error(s, got)
		}
	}
}

func TestProxyHintHidesCredentials(t *testing.T) {
	if got := proxyHint(mustURL(t, "http://user:pass@p:8080")); got != "http://p:8080" {
		t.Fatal(got)
	}
}

// Go reads the proxy environment once per process, so env-dependent checks run in a child process.
func inChild(t *testing.T, test string, env ...string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+test+"$", "-test.v")
	cmd.Env = append(os.Environ(), "LENS_PROXY_CHILD=1", "HTTP_PROXY=", "http_proxy=", "NO_PROXY=", "no_proxy=")
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: "+test) {
		t.Fatalf("%s: %v\n%s", test, err, out)
	}
}

func TestEnvironmentProxyWins(t *testing.T) {
	inChild(t, "TestChildEnvironmentProxy", "HTTPS_PROXY=http://e:3", "https_proxy=")
}

func TestChildEnvironmentProxy(t *testing.T) {
	if os.Getenv("LENS_PROXY_CHILD") == "" {
		t.Skip("run by TestEnvironmentProxyWins")
	}
	req, _ := http.NewRequest("POST", TokenURL, nil)
	u, err := proxyFunc()(req)
	if err != nil || u == nil || u.String() != "http://e:3" {
		t.Fatal(u, err)
	}
}

func TestTokenTransportErrorSaysWhichProxy(t *testing.T) {
	c := NewClient(testCfg)
	c.TokenURL = "http://127.0.0.1:1/oauth/token" // nothing listens on port 1; never proxied
	_, err := c.FetchToken()
	if m := apiErr(t, err); !strings.HasPrefix(m, "token exchange failed: ") || !strings.HasSuffix(m, "(no proxy found)") {
		t.Fatal(m)
	}
	inChild(t, "TestChildTokenErrorNamesProxy", "HTTPS_PROXY=http://u:pw@127.0.0.1:1", "https_proxy=")
}

func TestChildTokenErrorNamesProxy(t *testing.T) {
	if os.Getenv("LENS_PROXY_CHILD") == "" {
		t.Skip("run by TestTokenTransportErrorSaysWhichProxy")
	}
	_, err := NewClient(testCfg).FetchToken() // the real https TokenURL, through a proxy that refuses
	m := apiErr(t, err)
	if !strings.Contains(m, "(proxy: http://127.0.0.1:1)") || strings.Contains(m, "pw") {
		t.Fatal(m)
	}
}

// Like Python's urllib: once any proxy variable is set, the Windows settings are not consulted, so NO_PROXY
// can send the Lens calls direct.
func TestAnyProxyVariableTurnsTheWindowsSettingsOff(t *testing.T) {
	inChild(t, "TestChildNoProxyBeatsWindows", "HTTPS_PROXY=http://e:3", "https_proxy=", "NO_PROXY=.poly.com")
}

func TestChildNoProxyBeatsWindows(t *testing.T) {
	if os.Getenv("LENS_PROXY_CHILD") == "" {
		t.Skip("run by TestAnyProxyVariableTurnsTheWindowsSettingsOff")
	}
	old := winSettings
	winSettings = func() (uint32, string, string) { return 1, "w:1", "" }
	defer func() { winSettings = old }()
	req, _ := http.NewRequest("POST", TokenURL, nil)
	if u, err := proxyFunc()(req); u != nil || err != nil {
		t.Fatal("went through", u, err)
	}
}

func TestWindowsSettingsApplyWhenNoVariableIsSet(t *testing.T) {
	old := winSettings
	winSettings = func() (uint32, string, string) { return 1, "w:1", "" }
	defer func() { winSettings = old }()
	req, _ := http.NewRequest("POST", TokenURL, nil)
	getenv := func(string) string { return "" }
	if u, _ := proxyFuncWith(getenv)(req); u == nil || u.String() != "http://w:1" {
		t.Fatal(u)
	}
}
