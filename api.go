package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	TokenURL = "https://login.lens.poly.com/oauth/token"
	APIURL   = "https://api.silica-prod01.io.lens.poly.com/graphql"
	Timeout  = 30 * time.Second
)

var (
	writeWords = regexp.MustCompile(`\b(mutation|subscription)\b`)
	queryStart = regexp.MustCompile(`^query\b`)
)

// Redact replaces each non-empty secret with *** and caps the result at max runes.
func Redact(text string, secrets []string, max int) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		// Also as a JSON string echoes it: < > & as \u003c..., and / perhaps as \/.
		js, _ := json.Marshal(s)
		esc := string(js[1 : len(js)-1])
		for _, form := range []string{s, esc, strings.ReplaceAll(esc, "/", `\/`)} {
			text = strings.ReplaceAll(text, form, "***")
		}
	}
	if r := []rune(text); len(r) > max {
		return string(r[:max])
	}
	return text
}

// CheckReadOnly refuses anything but a query with no mutation/subscription.
func CheckReadOnly(doc string) error {
	var kept []string
	for _, l := range strings.Split(doc, "\n") {
		if !strings.HasPrefix(strings.TrimLeft(l, " \t\r\f\v"), "#") {
			kept = append(kept, l)
		}
	}
	if !queryStart.MatchString(strings.TrimLeft(strings.Join(kept, "\n"), " \t\r\n\f\v")) {
		return &ApiError{"refusing non-query GraphQL document (tool is read-only)"}
	}
	// Scan the original, not the comment-stripped body: a `#` line inside a block string is not a comment.
	if writeWords.MatchString(doc) {
		return &ApiError{"refusing GraphQL document containing mutation/subscription (tool is read-only)"}
	}
	return nil
}

// Client is the only thing that touches the network; Post refuses a non-query before it sends a byte.
type Client struct {
	Cfg              Config
	HTTP             *http.Client
	TokenURL, APIURL string
}

func NewClient(cfg Config) *Client {
	// Timeouts per step, like urllib's per-socket-operation timeout: a slow but answering server is not cut off.
	tr := &http.Transport{
		Proxy:                 proxyFunc(),
		DialContext:           (&net.Dialer{Timeout: Timeout}).DialContext,
		TLSHandshakeTimeout:   Timeout,
		ResponseHeaderTimeout: Timeout,
	}
	// Never follow a redirect: a 307/308 would re-POST the form, client secret included, wherever it points.
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// ponytail: a body that stalls mid-read is only caught by this whole-request cap; per-read deadlines if it matters.
	return &Client{Cfg: cfg, HTTP: &http.Client{Transport: tr, CheckRedirect: noRedirect, Timeout: 5 * time.Minute}, TokenURL: TokenURL, APIURL: APIURL}
}

// fail builds a stage-named error; extra are redacted on top of the client id/secret: pass the bearer token
// wherever a server-supplied string reaches the message, since a gateway can echo request headers.
func (c *Client) fail(stage, detail string, extra ...string) *ApiError {
	// Also as the token form encoded them: a server echoing the form body shows them that way.
	secrets := []string{c.Cfg.ClientSecret, url.QueryEscape(c.Cfg.ClientSecret), c.Cfg.ClientID, url.QueryEscape(c.Cfg.ClientID)}
	return &ApiError{stage + ": " + Redact(detail, append(secrets, extra...), 500)}
}

// call POSTs and decodes the JSON reply; any failure, a malformed URL included, is a stage-named ApiError.
func (c *Client) call(stage, u string, body []byte, header http.Header, secrets ...string) (any, error) {
	req, err := http.NewRequest("POST", u, bytes.NewReader(body))
	if err != nil {
		return nil, c.fail(stage, err.Error(), secrets...)
	}
	req.Header = header
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if stage == tokenStage { // the first connection: say which proxy it went through, so a PAC-only network is diagnosable
			e := c.fail(stage, err.Error(), secrets...)
			e.Msg += " " + c.proxyNote(req) // after Redact, so the length cap cannot cut it off
			return nil, e
		}
		return nil, c.fail(stage, err.Error(), secrets...)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 100_000)) // bounded: Redact caps the text, not the read
		return nil, c.fail(stage, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.ToValidUTF8(string(b), "�")), secrets...)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, c.fail(stage, err.Error(), secrets...)
	}
	v, err := Decode(b)
	if err != nil {
		return nil, c.fail(stage, "response was not JSON: "+err.Error(), secrets...)
	}
	return v, nil
}

const tokenStage = "token exchange failed"

func (c *Client) proxyNote(req *http.Request) string {
	if t, ok := c.HTTP.Transport.(*http.Transport); ok && t.Proxy != nil {
		if u, err := t.Proxy(req); err == nil && u != nil {
			return "(proxy: " + proxyHint(u) + ")"
		}
	}
	return "(no proxy found)"
}

func (c *Client) FetchToken() (string, error) {
	const stage = tokenStage
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.Cfg.ClientID}, "client_secret": {c.Cfg.ClientSecret}}
	out, err := c.call(stage, c.TokenURL, []byte(form.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}})
	if err != nil {
		return "", err
	}
	o, _ := out.(Obj)
	tok, _ := o.Get("access_token")
	if s, _ := tok.(string); s != "" {
		return s, nil
	}
	return "", c.fail(stage, "response had no access_token")
}

func (c *Client) Post(token, doc string, vars map[string]any) (Obj, error) {
	if err := CheckReadOnly(doc); err != nil { // must stay first: nothing is sent for a write
		return nil, err
	}
	const stage = "fetch failed"
	if vars == nil {
		vars = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"query": doc, "variables": vars})
	if err != nil {
		return nil, c.fail(stage, err.Error(), token)
	}
	out, err := c.call(stage, c.APIURL, body,
		http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer " + token}}, token)
	if err != nil {
		return nil, err
	}
	o, ok := out.(Obj)
	if !ok {
		return nil, c.fail(stage, "response was not a JSON object", token)
	}
	if errs, _ := o.Get("errors"); truthy(errs) {
		var msgs []string
		if l, ok := errs.([]any); ok {
			for _, e := range l {
				if eo, ok := e.(Obj); ok {
					if m, ok := eo.Get("message"); ok {
						e = m
					}
				}
				msgs = append(msgs, pyStr(e))
			}
		} else {
			msgs = []string{pyStr(errs)}
		}
		return nil, c.fail(stage, strings.Join(msgs, "; "), token)
	}
	data, _ := o.Get("data")
	d, ok := data.(Obj)
	if !ok {
		return nil, c.fail(stage, "response had no data", token)
	}
	return d, nil
}

// truthy is Python's truth value of a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case Obj:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}
	return true
}

// pyStr is how Python's str()/f-string shows a decoded JSON value; containers as compact JSON.
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return x
	case json.Number:
		return string(x)
	}
	return compactJSON(v)
}

// compactJSON is a decoded value as one line of JSON, non-ASCII kept as is.
func compactJSON(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
