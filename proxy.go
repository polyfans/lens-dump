package main

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// proxyFunc is the environment's proxy (HTTPS_PROXY/HTTP_PROXY/NO_PROXY) if it names one, else the
// Windows proxy settings, which is what Python's urllib read. PAC scripts are not supported.
func proxyFunc() func(*http.Request) (*url.URL, error) { return proxyFuncWith(os.Getenv) }

var winSettings = readWinProxy

func proxyFuncWith(getenv func(string) string) func(*http.Request) (*url.URL, error) {
	// Like Python's urllib: once any proxy variable is set, the environment alone decides, so NO_PROXY can
	// send a request direct even when Windows names a proxy.
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		if getenv(k) != "" {
			return http.ProxyFromEnvironment
		}
	}
	win := winProxy(winSettings())
	return func(req *http.Request) (*url.URL, error) { return win(req.URL), nil }
}

// winProxy reads Internet Settings' ProxyEnable/ProxyServer/ProxyOverride the way Python's urllib does;
// nil means direct.
func winProxy(enable uint32, server, override string) func(*url.URL) *url.URL {
	direct := func(*url.URL) *url.URL { return nil }
	if enable != 1 || server == "" {
		return direct
	}
	proxies := map[string]*url.URL{}
	if !strings.ContainsAny(server, "=;") {
		server = "http=" + server + ";https=" + server
	}
	for _, p := range strings.Split(server, ";") {
		scheme, addr, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || addr == "" {
			continue
		}
		if !strings.Contains(addr, "://") {
			addr = "http://" + addr // the default proxy type of Windows is HTTP
		}
		if u, err := url.Parse(addr); err == nil {
			proxies[strings.ToLower(scheme)] = u
		}
	}
	var bypass []*regexp.Regexp
	local := false
	for _, p := range strings.Split(override, ";") {
		switch p = strings.TrimSpace(p); p {
		case "":
		case "<local>":
			local = true
		default:
			q := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(p))
			bypass = append(bypass, regexp.MustCompile("(?i)^"+q+"$"))
		}
	}
	return func(u *url.URL) *url.URL {
		host := u.Hostname()
		if local && !strings.Contains(host, ".") {
			return nil
		}
		for _, re := range bypass {
			if re.MatchString(host) {
				return nil
			}
		}
		return proxies[u.Scheme]
	}
}

// proxyHint names a proxy by scheme and host only, never its user info.
func proxyHint(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}
