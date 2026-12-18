package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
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
	// OnWait is told when Post waits for the rate limit, or asks for smaller pages: for how long, and why.
	OnWait func(wait time.Duration, why string)
	// What the last response said about the cost budget, and what each query document cost last time.
	remaining   float64
	reset       time.Duration
	budgetKnown bool
	cost        map[string]float64
	lastCost    float64
	// smaller is the query document to send instead of one that cost more than one query may.
	smaller map[string]string
	// answered counts the queries that worked; token, once set, replaces the one Post was given (renewed).
	answered int
	token    string
	renewed  bool
	// sizeGen counts page-size halvings: a paging loop that sees it change starts over (see devicePages).
	sizeGen int
	// Refused names the devices left out or cut short because the API refused them; Devices are then incomplete.
	Refused []string
	// Log is one line per request and what came of it, written to a file when a fetch fails: safe to send, as
	// every line is redacted (credentials, tokens, tenant id) and holds no record. step names the request.
	Log    []string
	step   string
	tokens []string
}

// logf adds a line to Log, timestamped and redacted.
func (c *Client) logf(format string, a ...any) {
	secrets := []string{c.Cfg.ClientSecret, url.QueryEscape(c.Cfg.ClientSecret), c.Cfg.ClientID, url.QueryEscape(c.Cfg.ClientID)}
	for _, t := range c.tokens {
		if len(t) >= 8 { // a real token is long; a test's "tok" would blank out every "token"
			secrets = append(secrets, t)
		}
	}
	if len(c.Cfg.TenantID) >= 4 {
		secrets = append(secrets, c.Cfg.TenantID)
	}
	c.Log = append(c.Log, time.Now().UTC().Format("15:04:05.000")+" "+Redact(fmt.Sprintf(format, a...), secrets, 2000))
}

// rateHeaders are the documented cost headers and Retry-After, logged as "missing" when absent; any other header
// about limits, and Via/Server (a proxy or gateway that answered), are logged when present.
var (
	rateHeaders  = []string{"ratelimit-limit", "ratelimit-remaining", "ratelimit-reset", "graphql-ratelimit-querycost", "retry-after"}
	otherHeaders = regexp.MustCompile(`(?i)ratelimit|cost|quota|throttl|^via$|^server$`)
)

func headerLog(h http.Header) string {
	var out []string
	for _, k := range rateHeaders {
		v := h.Get(k)
		if v == "" {
			v = "missing"
		}
		out = append(out, k+"="+v)
	}
	var more []string
	for k, v := range h {
		if lk := strings.ToLower(k); otherHeaders.MatchString(lk) && !slices.Contains(rateHeaders, lk) {
			more = append(more, lk+"="+strings.Join(v, ","))
		}
	}
	sort.Strings(more)
	return strings.Join(append(out, more...), " ")
}

// errorLog is a GraphQL errors value with what helps to tell its cause: message, code and path, no stack trace.
func errorLog(errs any) string {
	l, ok := errs.([]any)
	if !ok {
		return pyStr(errs)
	}
	var out []string
	for _, e := range l {
		eo, _ := e.(Obj)
		var keep Obj
		for _, k := range []string{"message", "path"} {
			if v, ok := eo.Get(k); ok {
				keep = append(keep, Field{k, v})
			}
		}
		ext, _ := eo.Get("extensions")
		xo, _ := ext.(Obj)
		if code, ok := xo.Get("code"); ok {
			keep = append(keep, Field{"code", code})
		}
		out = append(out, compactJSON(keep))
	}
	return strings.Join(out, " ")
}

// The query cost model (api.lens.poly.com/docs/graphql/getting-started#query-cost-model): one query may cost at
// most 10,000 points, and all queries together 100,000 points, a balance that resets every 60 seconds. Every
// response reports the cost and what is left in headers. Post waits for the reset before a query the balance
// cannot pay, waits and asks again when one is refused anyway (at most RateRetries times), and halves the page
// size of a query that costs more than 10,000 points on its own.
const (
	RateWait    = 61 * time.Second // when the server says nothing about the reset
	RateRetries = 5
)

var (
	// The documented refusal of one query: "GraphQL query cost of 12345 points exceeds maximum cost limit of
	// 10000 points." (HTTP 400). Waiting does not help; smaller pages do.
	costCap = regexp.MustCompile(`(?i)cost of (\d+) points exceeds maximum cost limit of (\d+)`)
	// A spent balance: its wording is not documented, so any error speaking of these counts.
	rateWords = regexp.MustCompile(`(?i)rate.?limit|query.?cost|cost.?limit|throttl|too many requests`)
	pageSize  = regexp.MustCompile(`\b(first|limit|pageSize): (\d+)`)
	// A refusal of the caller: a missing permission, a token that ran out, or a record the client may not read
	// (device(id:) answers HTTP 403 "Authorization failed" for one, seen live 2026-12-18).
	authFail = regexp.MustCompile(`(?i)authori[sz]ation failed|unauthori[sz]ed|forbidden|HTTP 40[13]\b`)
)

var sleep = time.Sleep // replaced by tests

func NewClient(cfg Config) *Client {
	// Timeouts per step, like urllib's per-socket-operation timeout: a slow but answering server is not cut off.
	tr := &http.Transport{
		Proxy:                 proxyFunc(),
		DialContext:           (&net.Dialer{Timeout: Timeout}).DialContext,
		TLSHandshakeTimeout:   Timeout,
		ResponseHeaderTimeout: Timeout,
	}
	if cfg.Insecure {
		// A network that inspects TLS presents its own certificate; the user has accepted that it can read along.
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	// Never follow a redirect: a 307/308 would re-POST the form, client secret included, wherever it points.
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// ponytail: a body that stalls mid-read is only caught by this whole-request cap; per-read deadlines if it matters.
	return &Client{Cfg: cfg, HTTP: &http.Client{Transport: tr, CheckRedirect: noRedirect, Timeout: 5 * time.Minute}, TokenURL: TokenURL, APIURL: APIURL,
		cost: map[string]float64{}, smaller: map[string]string{}}
}

// fail builds a stage-named error; extra are redacted on top of the client id/secret: pass the bearer token
// wherever a server-supplied string reaches the message, since a gateway can echo request headers.
func (c *Client) fail(stage, detail string, extra ...string) *ApiError {
	// Also as the token form encoded them: a server echoing the form body shows them that way.
	secrets := []string{c.Cfg.ClientSecret, url.QueryEscape(c.Cfg.ClientSecret), c.Cfg.ClientID, url.QueryEscape(c.Cfg.ClientID)}
	return &ApiError{stage + ": " + Redact(detail, append(secrets, extra...), 500)}
}

// call POSTs and decodes the JSON reply; any failure, a malformed URL included, is a stage-named ApiError. wait
// is how long to wait before asking again when the reply was HTTP 429, else 0.
func (c *Client) call(stage, u string, body []byte, header http.Header, secrets ...string) (v any, wait time.Duration, err error) {
	req, err := http.NewRequest("POST", u, bytes.NewReader(body))
	if err != nil {
		return nil, 0, c.fail(stage, err.Error(), secrets...)
	}
	req.Header = header
	what := c.step
	if stage == tokenStage {
		what = "token"
	}
	if m := pageSize.FindString(string(body)); m != "" {
		what += " (" + m + ")"
	}
	start := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.logf("%s: no answer after %v: %v", what, time.Since(start).Round(time.Millisecond), err)
		e := c.fail(stage, err.Error(), secrets...)
		var unknown x509.UnknownAuthorityError
		var invalid x509.CertificateInvalidError
		var hostname x509.HostnameError
		if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostname) {
			e.Msg += " (the certificate is not trusted: on a network that inspects TLS, see --insecure)"
		}
		if stage == tokenStage { // the first connection: say which proxy it went through, so a PAC-only network is diagnosable
			e.Msg += " " + c.proxyNote(req) // after Redact, so the length cap cannot cut it off
		}
		return nil, 0, e
	}
	defer resp.Body.Close()
	c.budget(resp.Header)
	entry := fmt.Sprintf("%s: HTTP %d after %v; %s", what, resp.StatusCode, time.Since(start).Round(time.Millisecond), headerLog(resp.Header))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 100_000)) // bounded: Redact caps the text, not the read
		if v, err := Decode(b); err == nil {
			if o, ok := v.(Obj); ok {
				if errs, _ := o.Get("errors"); truthy(errs) {
					entry += "; errors: " + errorLog(errs)
				}
			}
		}
		c.logf("%s; %d bytes", entry, len(b))
		if resp.StatusCode == http.StatusTooManyRequests {
			wait = c.resetWait()
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 600 {
				wait = time.Duration(s) * time.Second
			}
		}
		text := strings.ToValidUTF8(string(b), "�")
		if v, err := Decode(b); err == nil { // a GraphQL refusal (the cost limit is HTTP 400): its messages, not its stack trace
			if o, ok := v.(Obj); ok {
				if errs, _ := o.Get("errors"); truthy(errs) {
					text = errorMessages(errs)
				}
			}
		}
		return nil, wait, c.fail(stage, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, text), secrets...)
	}
	b, err := io.ReadAll(resp.Body)
	c.logf("%s; %d bytes", entry, len(b))
	if err != nil {
		return nil, 0, c.fail(stage, err.Error(), secrets...)
	}
	if v, err = Decode(b); err != nil {
		return nil, 0, c.fail(stage, "response was not JSON: "+err.Error(), secrets...)
	}
	return v, 0, nil
}

const tokenStage = "token exchange failed"

// usesProxy: whether requests to the API go through a proxy (its address is not logged).
func (c *Client) usesProxy() bool {
	req, err := http.NewRequest("POST", c.APIURL, nil)
	return err == nil && c.proxyNote(req) != "(no proxy found)"
}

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
	out, _, err := c.call(stage, c.TokenURL, []byte(form.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}})
	if err != nil {
		return "", err
	}
	o, _ := out.(Obj)
	tok, _ := o.Get("access_token")
	exp, _ := o.Get("expires_in")
	c.logf("token: expires_in=%s", pyStr(exp))
	if s, _ := tok.(string); s != "" {
		c.tokens = append(c.tokens, s)
		return s, nil
	}
	return "", c.fail(stage, "response had no access_token")
}

const fetchStage = "fetch failed"

func (c *Client) Post(token, doc string, vars map[string]any) (Obj, error) {
	if err := CheckReadOnly(doc); err != nil { // must stay first: nothing is sent for a write
		return nil, err
	}
	if vars == nil {
		vars = map[string]any{}
	}
	orig := doc
	if d, ok := c.smaller[orig]; ok {
		doc = d
	}
	if !slices.Contains(c.tokens, token) {
		c.tokens = append(c.tokens, token)
	}
	for try := 0; ; {
		if c.token != "" {
			token = c.token
		}
		c.pace(doc)
		body, err := json.Marshal(map[string]any{"query": doc, "variables": vars})
		if err != nil {
			return nil, c.fail(fetchStage, err.Error(), token)
		}
		out, wait, err := c.post(token, body)
		if err == nil {
			c.answered++
			return out, nil
		}
		why := strings.TrimPrefix(err.Error(), fetchStage+": ")
		if authFail.MatchString(why) && c.answered > 0 && !c.renewed {
			// Refused after queries that worked: not the cost balance (that is HTTP 429, "Query cost allowance has
			// been exceeded", seen live 2026-12-18). Log what the API says is left anyway, and rule out the token.
			c.renewed = true
			c.costCheck(token)
			c.say(0, why+"; trying a new access token")
			tok, terr := c.FetchToken()
			if terr != nil {
				return nil, terr
			}
			c.token = tok
			continue
		}
		if m := costCap.FindStringSubmatch(why); m != nil && atof(m[1]) > atof(m[2]) {
			// This query alone costs too much: ask for half as many rows per page, and remember that.
			d, ok := halvePages(doc)
			if !ok {
				return nil, &ApiError{err.Error() + " (and it has no page size to make smaller)"}
			}
			doc, c.smaller[orig] = d, d
			c.sizeGen++
			c.say(0, why+"; asking for smaller pages")
			continue
		}
		if wait == 0 && rateWords.MatchString(why) {
			wait = c.resetWait()
		}
		if wait == 0 || try == RateRetries {
			return nil, err
		}
		try++
		c.say(wait, why)
		sleep(wait)
	}
}

func (c *Client) say(wait time.Duration, why string) {
	c.logf("waiting %v: %s", wait, why)
	if c.OnWait != nil {
		c.OnWait(wait, why)
	}
}

// pace waits for the balance to reset when what is left of it cannot pay for doc, judged by what doc cost the
// last time it was sent. A document not sent before, or a server that sends no cost headers, is not held.
func (c *Client) pace(doc string) {
	if cost, ok := c.cost[doc]; ok && c.budgetKnown && c.remaining < cost {
		w := c.resetWait()
		c.say(w, fmt.Sprintf("%.0f of the API's query cost budget left, the next query costs about %.0f", c.remaining, cost))
		sleep(w)
		c.budgetKnown = false // spent: the next response says what is left
	}
}

// budget reads the documented cost headers of a response: ratelimit-remaining, ratelimit-reset (seconds to the
// reset, or the time of it) and graphql-ratelimit-querycost. ponytail: their format is not documented; the first
// number in each is used.
func (c *Client) budget(h http.Header) {
	num := func(k string) (float64, bool) {
		m := regexp.MustCompile(`\d+(\.\d+)?`).FindString(h.Get(k))
		return atof(m), m != ""
	}
	rem, okRem := num("ratelimit-remaining")
	c.remaining, c.budgetKnown = rem, okRem
	c.reset = 0
	if r, ok := num("ratelimit-reset"); ok {
		if r > 1e9 { // a time, not a delay
			r = time.Until(time.Unix(int64(r), 0)).Seconds()
		}
		c.reset = time.Duration(r*float64(time.Second)) + time.Second // a second's margin for clocks
	}
	if cost, ok := num("graphql-ratelimit-querycost"); ok {
		c.lastCost = cost
	} else {
		c.lastCost = -1
	}
}

// resetWait is how long until the balance resets: as the server said, at most RateWait.
func (c *Client) resetWait() time.Duration {
	if c.reset > time.Second && c.reset <= RateWait {
		return c.reset
	}
	return RateWait
}

// halvePages halves every page size in doc (first:, limit:, pageSize:); false if it has none above 1.
func halvePages(doc string) (string, bool) {
	changed := false
	out := pageSize.ReplaceAllStringFunc(doc, func(m string) string {
		sub := pageSize.FindStringSubmatch(m)
		n, _ := strconv.Atoi(sub[2])
		if n <= 1 {
			return m
		}
		changed = true
		return fmt.Sprintf("%s: %d", sub[1], n/2)
	})
	return out, changed
}

func atof(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }

// errorMessages joins the messages of a GraphQL errors value.
func errorMessages(errs any) string {
	var msgs []string
	if l, ok := errs.([]any); ok {
		for _, e := range l {
			if eo, ok := e.(Obj); ok {
				m, ok := eo.Get("message")
				if !ok {
					continue // the documented cost refusal puts its stack trace in an error of its own
				}
				msg := pyStr(m)
				if path, _ := eo.Get("path"); truthy(path) {
					var at []string
					if pl, ok := path.([]any); ok {
						for _, x := range pl {
							at = append(at, pyStr(x))
						}
					}
					msg += " (at " + strings.Join(at, ".") + ")"
				}
				msgs = append(msgs, msg)
				continue
			}
			msgs = append(msgs, pyStr(e))
		}
	} else {
		msgs = []string{pyStr(errs)}
	}
	return strings.Join(msgs, "; ")
}

// QCost asks the API what is left of the cost balance (documented root field).
const QCost = `query Q { calculateQueryCost { queryCost costUsed costRemaining secondsToReset } }`

// costCheck logs what the API says is left of the cost balance.
func (c *Client) costCheck(token string) {
	step := c.step
	c.step = "cost check"
	defer func() { c.step = step }()
	body, _ := json.Marshal(map[string]any{"query": QCost, "variables": map[string]any{}})
	out, _, err := c.post(token, body)
	if err != nil {
		return
	}
	v, _ := out.Get("calculateQueryCost")
	c.logf("cost check: %s", compactJSON(v))
}

// post sends one query; wait > 0 when the API refused it with HTTP 429. What it cost is kept for pace.
func (c *Client) post(token string, body []byte) (Obj, time.Duration, error) {
	const stage = fetchStage
	var q struct{ Query string }
	json.Unmarshal(body, &q)
	out, wait, err := c.call(stage, c.APIURL, body,
		http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer " + token}}, token)
	if c.lastCost >= 0 {
		c.cost[q.Query] = c.lastCost
	}
	if err != nil {
		return nil, wait, err
	}
	o, ok := out.(Obj)
	if !ok {
		return nil, 0, c.fail(stage, "response was not a JSON object", token)
	}
	if errs, _ := o.Get("errors"); truthy(errs) {
		c.logf("%s: errors: %s", c.step, errorLog(errs))
		return nil, 0, c.fail(stage, errorMessages(errs), token)
	}
	data, _ := o.Get("data")
	d, ok := data.(Obj)
	if !ok {
		return nil, 0, c.fail(stage, "response had no data", token)
	}
	return d, 0, nil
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
