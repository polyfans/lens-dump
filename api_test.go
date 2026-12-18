package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

const qStub = "query Q($a: ID!) { tenant(id: $a) { id } }"

var testCfg = Config{ClientID: "the-client-id", ClientSecret: "supersecret", TenantID: "t"}

// seen records each request the test server received.
type seen struct {
	mu   sync.Mutex
	reqs []*http.Request
	body []string
}

func (s *seen) n() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.reqs) }

// fakeServer answers every request with handler; the client points both URLs at it.
func fakeServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body string)) (*Client, *seen) {
	t.Helper()
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs, s.body = append(s.reqs, r), append(s.body, string(b))
		s.mu.Unlock()
		handler(w, r, string(b))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(testCfg)
	c.TokenURL, c.APIURL = srv.URL+"/oauth/token", srv.URL+"/graphql"
	return c, s
}

func reply(status int, body string) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func apiErr(t *testing.T, err error) string {
	t.Helper()
	var ae *ApiError
	if !errors.As(err, &ae) {
		t.Fatalf("want *ApiError, got %T %v", err, err)
	}
	return ae.Msg
}

func TestCheckReadOnly(t *testing.T) {
	for _, ok := range []string{qStub, "  \n# a comment\n\n  query Q { tenant { id } }", "query Q { mutationCount subscriptions }"} {
		if err := CheckReadOnly(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"mutation M { upsertSite { id } }",
		"subscription S { deviceChanged { id } }",
		"query Q { tenant { id } }\nmutation M { deleteSite(id: 1) }",
		"# query Q\nmutation M { x }",
		"{ tenant { id } }",
		"query Q { a(x: \"\"\"\n# \"\"\") } mutation M { deleteSite(id: 1) }",
		"# mutation note\nquery Q { a }",
	} {
		if err := CheckReadOnly(bad); err == nil {
			t.Errorf("%q accepted", bad)
		} else {
			apiErr(t, err)
		}
	}
}

func TestPostCallsCheckReadOnlyBeforeAnyNetworkCall(t *testing.T) {
	c, s := fakeServer(t, reply(200, `{"data":{"x":1}}`))
	if _, err := c.Post("tok", "mutation M { x }", nil); err == nil {
		t.Fatal("mutation sent")
	}
	if s.n() != 0 {
		t.Fatal("a request was made")
	}
}

func TestPostSendsBearerHeaderAndJSONBody(t *testing.T) {
	c, s := fakeServer(t, reply(200, `{"data":{"tenant":{"id":"t"}}}`))
	out, err := c.Post("tok", qStub, map[string]any{"a": "t"})
	if err != nil {
		t.Fatal(err)
	}
	if string(EncodePython(out)) != string(EncodePython(Obj{{"tenant", Obj{{"id", "t"}}}})) {
		t.Fatalf("out %v", out)
	}
	r := s.reqs[0]
	if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
		t.Fatal(r.URL, r.Header)
	}
	var body map[string]any
	json.Unmarshal([]byte(s.body[0]), &body)
	if body["query"] != qStub || body["variables"].(map[string]any)["a"] != "t" {
		t.Fatal(s.body[0])
	}
}

func TestPostRaisesOnGraphQLErrors(t *testing.T) {
	c, _ := fakeServer(t, reply(200, `{"errors":[{"message":"boom"}],"data":null}`))
	_, err := c.Post("tok", qStub, nil)
	if !strings.Contains(apiErr(t, err), "boom") {
		t.Fatal(err)
	}
}

func TestPostFailuresAreNamedByStage(t *testing.T) {
	for _, h := range []func(http.ResponseWriter, *http.Request, string){
		reply(500, "oops"), reply(200, `{}`), reply(200, "<html>"), reply(200, `[1]`), reply(200, `{"data":[]}`),
	} {
		c, _ := fakeServer(t, h)
		_, err := c.Post("tok", qStub, nil)
		if !strings.HasPrefix(apiErr(t, err), "fetch failed: ") {
			t.Error(err)
		}
	}
}

func TestFetchTokenPostsClientCredentialsAndReturnsTheToken(t *testing.T) {
	c, s := fakeServer(t, reply(200, `{"access_token":"abc"}`))
	tok, err := c.FetchToken()
	if err != nil || tok != "abc" {
		t.Fatal(tok, err)
	}
	if s.reqs[0].URL.Path != "/oauth/token" {
		t.Fatal(s.reqs[0].URL)
	}
	parts := strings.Split(s.body[0], "&")
	sort.Strings(parts)
	if strings.Join(parts, "&") != "client_id=the-client-id&client_secret=supersecret&grant_type=client_credentials" {
		t.Fatal(parts)
	}
}

func TestFetchTokenFailuresAreNamedByStage(t *testing.T) {
	for _, h := range []func(http.ResponseWriter, *http.Request, string){
		reply(401, "unauthorized"), reply(200, `{"error":"nope"}`), reply(200, `{"access_token":""}`),
	} {
		c, _ := fakeServer(t, h)
		_, err := c.FetchToken()
		if !strings.HasPrefix(apiErr(t, err), "token exchange failed: ") {
			t.Error(err)
		}
	}
}

func TestMalformedURLsAreNamedByStage(t *testing.T) {
	c, s := fakeServer(t, reply(200, `{"access_token":"abc","data":{}}`))
	c.TokenURL, c.APIURL = "token.example.com/oauth", "api.example.com/graphql"
	_, err := c.FetchToken()
	if !strings.HasPrefix(apiErr(t, err), "token exchange failed: ") {
		t.Error(err)
	}
	_, err = c.Post("tok", qStub, nil)
	if !strings.HasPrefix(apiErr(t, err), "fetch failed: ") {
		t.Error(err)
	}
	if s.n() != 0 {
		t.Fatal("request reached the server")
	}
}

func TestErrorsRedactTheClientSecretAndID(t *testing.T) {
	c, _ := fakeServer(t, reply(401, "bad client the-client-id with supersecret"))
	_, err := c.FetchToken()
	if m := apiErr(t, err); strings.Contains(m, "supersecret") || strings.Contains(m, "the-client-id") {
		t.Fatal(m)
	}
	// transport error: Go's message quotes the URL (a closed local port, so nothing leaves the machine)
	c.TokenURL = "http://127.0.0.1:1/supersecret/the-client-id"
	_, err = c.FetchToken()
	if m := apiErr(t, err); strings.Contains(m, "supersecret") {
		t.Fatal(m)
	}
}

func TestGraphQLErrorsAreRedactedToo(t *testing.T) {
	c, _ := fakeServer(t, reply(200, `{"errors":[{"message":"leaked supersecret"}]}`))
	_, err := c.Post("tok", qStub, nil)
	if strings.Contains(apiErr(t, err), "supersecret") {
		t.Fatal(err)
	}
}

func TestTheBearerTokenIsRedactedFromEveryServerSuppliedMessage(t *testing.T) {
	tok := "tok-0123456789"
	for _, h := range []func(http.ResponseWriter, *http.Request, string){
		reply(502, "echo Authorization: Bearer "+tok),
		reply(200, `{"errors":[{"message":"echo `+tok+`"}]}`),
	} {
		c, _ := fakeServer(t, h)
		_, err := c.Post(tok, qStub, nil)
		if m := apiErr(t, err); !strings.Contains(m, "echo") || strings.Contains(m, tok) {
			t.Error(m)
		}
	}
	c := NewClient(testCfg)
	c.APIURL = "http://127.0.0.1:1/" + tok
	_, err := c.Post(tok, qStub, nil)
	if m := apiErr(t, err); strings.Contains(m, tok) {
		t.Error(m)
	}
}

func TestAnErrorBodyIsReadBoundedAndCapped(t *testing.T) {
	c, _ := fakeServer(t, reply(500, strings.Repeat("x", 1_000_000)))
	_, err := c.Post("tok", qStub, nil)
	m := strings.TrimPrefix(apiErr(t, err), "fetch failed: ")
	if utf8.RuneCountInString(m) > 500 {
		t.Fatal(len(m))
	}
}

func TestRedact(t *testing.T) {
	if got := Redact("a SECRET b ID", []string{"SECRET", "", "ID"}, 500); got != "a *** b ***" {
		t.Fatal(got)
	}
	if len(Redact(strings.Repeat("x", 5000), nil, 500)) > 500 || len(Redact(strings.Repeat("x", 50), nil, 10)) != 10 {
		t.Fatal("not capped")
	}
	if got := Redact("üüü", nil, 2); got != "üü" {
		t.Fatal(got)
	}
	// A server that echoes a secret inside JSON escapes its / and its < > &.
	if got := Redact(`{"e": "a\/b\u003cc"}`, []string{"a/b<c"}, 500); got != `{"e": "***"}` {
		t.Fatal(got)
	}
}

func TestErrorsRedactTheSecretAsTheFormEncodedIt(t *testing.T) {
	c, _ := fakeServer(t, func(w http.ResponseWriter, _ *http.Request, body string) {
		w.WriteHeader(400)
		io.WriteString(w, "bad request: "+body) // an OAuth server echoing the form back
	})
	c.Cfg.ClientSecret, c.Cfg.ClientID = "s+c/r=t &x", "id/1+2"
	_, err := c.FetchToken()
	m := apiErr(t, err)
	for _, leak := range []string{"s%2Bc%2Fr%3Dt", "s+c/r=t", "id%2F1%2B2"} {
		if strings.Contains(m, leak) {
			t.Errorf("leaked %q: %s", leak, m)
		}
	}
	if !strings.Contains(m, "bad request") {
		t.Fatal(m)
	}
}

func TestARedirectIsNeverFollowed(t *testing.T) {
	other, s := fakeServer(t, reply(200, `{"access_token":"stolen"}`))
	c, _ := fakeServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		http.Redirect(w, r, other.TokenURL, http.StatusTemporaryRedirect) // 307 re-POSTs the form, secret included
	})
	_, err := c.FetchToken()
	if m := apiErr(t, err); !strings.HasPrefix(m, "token exchange failed: HTTP 307") {
		t.Fatal(m)
	}
	if s.n() != 0 {
		t.Fatal("the credentials were re-sent to the redirect target")
	}
}

// urllib's 30 s timeout applied per socket operation; a whole-request cap of 30 s would fail a slow but
// progressing page that Python fetched (the live server took 15-30 s on some getPolicies calls).
func TestTimeoutsArePerStepNotPerRequest(t *testing.T) {
	c := NewClient(testCfg)
	tr := c.HTTP.Transport.(*http.Transport)
	if tr.ResponseHeaderTimeout != Timeout || tr.TLSHandshakeTimeout != Timeout {
		t.Fatal(tr.ResponseHeaderTimeout, tr.TLSHandshakeTimeout)
	}
	if c.HTTP.Timeout != 0 && c.HTTP.Timeout < 5*Timeout {
		t.Fatal("whole-request cap", c.HTTP.Timeout)
	}
}

// A network that inspects TLS shows its own certificate: refused, with a hint, unless --insecure says otherwise.
func TestInsecureSkipsTheCertificateCheckAndOnlyThen(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"access_token":"tok"}`)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(testCfg)
	c.TokenURL = srv.URL
	_, err := c.FetchToken()
	if m := apiErr(t, err); !strings.Contains(m, "certificate") || !strings.Contains(m, "--insecure") {
		t.Fatal(m)
	}
	cfg := testCfg
	cfg.Insecure = true
	c = NewClient(cfg)
	c.TokenURL = srv.URL
	if tok, err := c.FetchToken(); err != nil || tok != "tok" {
		t.Fatal(tok, err)
	}
}

// rateLimited answers the first n requests with a rate-limit reply, then with data.
func rateLimited(n int, status int, header, body string) func(http.ResponseWriter, *http.Request, string) {
	calls := 0
	return func(w http.ResponseWriter, _ *http.Request, _ string) {
		if calls++; calls <= n {
			if header != "" {
				w.Header().Set("Retry-After", header)
			}
			w.WriteHeader(status)
			io.WriteString(w, body)
			return
		}
		io.WriteString(w, `{"data":{"x":1}}`)
	}
}

func noSleep(t *testing.T) *[]time.Duration {
	var waits []time.Duration
	old := sleep
	sleep = func(d time.Duration) { waits = append(waits, d) }
	t.Cleanup(func() { sleep = old })
	return &waits
}

// The API limits the query cost per minute: wait for the limit to reset and ask again, saying so.
func TestARateLimitedRequestWaitsAndIsSentAgain(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, rateLimited(2, 200, "", `{"errors":[{"message":"Query cost limit exceeded, try again later"}],"data":null}`))
	var said []string
	c.OnWait = func(d time.Duration, why string) { said = append(said, fmt.Sprint(d, " ", why)) }
	if _, err := c.Post("tok", qStub, nil); err != nil {
		t.Fatal(err)
	}
	eq(t, s.n(), 3)
	eq(t, *waits, []time.Duration{RateWait, RateWait})
	eq(t, said, []string{"1m1s Query cost limit exceeded, try again later", "1m1s Query cost limit exceeded, try again later"})
}

func TestAnHTTP429WaitsAsLongAsTheServerSays(t *testing.T) {
	waits := noSleep(t)
	c, _ := fakeServer(t, rateLimited(1, 429, "7", `Too Many Requests`))
	if _, err := c.Post("tok", qStub, nil); err != nil {
		t.Fatal(err)
	}
	eq(t, *waits, []time.Duration{7 * time.Second})
	waits = noSleep(t)
	c, _ = fakeServer(t, rateLimited(1, 429, "", `slow down`))
	if _, err := c.Post("tok", qStub, nil); err != nil {
		t.Fatal(err)
	}
	eq(t, *waits, []time.Duration{RateWait})
}

func TestARateLimitThatDoesNotLiftEndsTheFetch(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, rateLimited(100, 429, "", `rate limit`))
	_, err := c.Post("tok", qStub, nil)
	if m := apiErr(t, err); !strings.HasPrefix(m, "fetch failed: HTTP 429") {
		t.Fatal(m)
	}
	eq(t, len(*waits), RateRetries)
	eq(t, s.n(), RateRetries+1)
	// Any other error is not waited for.
	waits = noSleep(t)
	c, _ = fakeServer(t, reply(200, `{"errors":[{"message":"boom"}],"data":null}`))
	c.Post("tok", qStub, nil)
	eq(t, len(*waits), 0)
}

// The documented refusal of a query that alone costs more than one query may (HTTP 400, the message and the stack
// trace in two error objects).
const costRefusal = `{"errors":[{"message":"GraphQL query cost of 12000 points exceeds maximum cost limit of 10000 points."},` +
	`{"extensions":{"code":"INTERNAL_SERVICE_ERROR","stacktrace":["GraphQLError: GraphQL query cost ..."]}}]}`

const qPaged = "query Q($tok: String) { deviceSearch(params: {pageSize: 100, nextToken: $tok}) { edges { node { id } } } }"

func TestAQueryThatCostsTooMuchIsAskedForInSmallerPages(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, func(w http.ResponseWriter, _ *http.Request, body string) {
		if strings.Contains(body, "pageSize: 100") {
			w.WriteHeader(400)
			io.WriteString(w, costRefusal)
			return
		}
		io.WriteString(w, `{"data":{"x":1}}`)
	})
	var said []string
	c.OnWait = func(d time.Duration, why string) { said = append(said, fmt.Sprint(d, " ", why)) }
	for i := 0; i < 2; i++ {
		if _, err := c.Post("tok", qPaged, nil); err != nil {
			t.Fatal(err)
		}
	}
	eq(t, s.n(), 3) // refused once; the second call asks for 50 straight away
	if !strings.Contains(s.body[1], "pageSize: 50") || !strings.Contains(s.body[2], "pageSize: 50") {
		t.Fatal(s.body)
	}
	eq(t, len(*waits), 0)
	eq(t, said, []string{"0s HTTP 400: GraphQL query cost of 12000 points exceeds maximum cost limit of 10000 points.; asking for smaller pages"})
}

func TestAQueryWithNoPageSizeThatCostsTooMuchFailsAtOnce(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, reply(400, costRefusal))
	_, err := c.Post("tok", qStub, nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum cost limit") || !strings.Contains(err.Error(), "no page size") ||
		strings.Contains(err.Error(), "stacktrace") {
		t.Fatal(err)
	}
	eq(t, s.n(), 1)
	eq(t, len(*waits), 0)
}

// Every response says what the query cost and what is left of the balance: a query the rest cannot pay waits for
// the reset instead of being refused.
func TestAQueryTheBalanceCannotPayWaitsForTheReset(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, func(w http.ResponseWriter, _ *http.Request, body string) {
		w.Header().Set("graphql-ratelimit-querycost", "6505")
		w.Header().Set("ratelimit-remaining", "5000")
		w.Header().Set("ratelimit-reset", "12")
		io.WriteString(w, `{"data":{"x":1}}`)
	})
	c.Post("tok", qStub, nil) // first sent: nothing known yet
	eq(t, len(*waits), 0)
	c.Post("tok", qPaged, nil) // another query, cost unknown: not held
	eq(t, len(*waits), 0)
	c.Post("tok", qStub, nil) // costs 6505, 5000 left: wait the 12 s (and a second)
	eq(t, *waits, []time.Duration{13 * time.Second})
	eq(t, s.n(), 3)
}

func TestARefusalWaitsAsLongAsTheResetHeaderSays(t *testing.T) {
	waits := noSleep(t)
	calls := 0
	c, _ := fakeServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		if calls++; calls == 1 {
			w.Header().Set("ratelimit-reset", "20")
			w.WriteHeader(400)
			io.WriteString(w, `{"errors":[{"message":"Query cost budget used up: rate limited"}]}`)
			return
		}
		io.WriteString(w, `{"data":{"x":1}}`)
	})
	if _, err := c.Post("tok", qStub, nil); err != nil {
		t.Fatal(err)
	}
	eq(t, *waits, []time.Duration{21 * time.Second})
}

// A field the API client may not read fails alone: the error says where, so the stage and field can be found.
func TestAGraphQLErrorSaysWhereItHappened(t *testing.T) {
	c, _ := fakeServer(t, reply(200, `{"errors":[{"message":"Authorization failed","path":["getPolicies",3,"configurationAttributes"]}],"data":{"getPolicies":null}}`))
	_, err := c.Post("tok", qStub, nil)
	eq(t, apiErr(t, err), "fetch failed: Authorization failed (at getPolicies.3.configurationAttributes)")
}

// authFlaky refuses the n requests after the first with "Authorization failed", then answers; tokens it hands out
// are numbered, and it records the bearer each GraphQL request came with.
func authFlaky(n int) (func(http.ResponseWriter, *http.Request, string), *[]string) {
	var bearers []string
	calls, tokens := 0, 0
	return func(w http.ResponseWriter, r *http.Request, body string) {
		if r.URL.Path == "/oauth/token" {
			tokens++
			fmt.Fprintf(w, `{"access_token":"tok%d"}`, tokens)
			return
		}
		if strings.Contains(body, "calculateQueryCost") { // the cost check after a refusal: not counted
			io.WriteString(w, `{"data":{"calculateQueryCost":null}}`)
			return
		}
		bearers = append(bearers, r.Header.Get("Authorization"))
		if calls++; calls > 1 && calls <= n+1 {
			io.WriteString(w, `{"errors":[{"message":"Authorization failed"}],"data":null}`)
			return
		}
		io.WriteString(w, `{"data":{"x":1}}`)
	}, &bearers
}

// "Authorization failed" after queries that worked is not the cost balance (that is HTTP 429): a new token is
// tried once, without waiting, and kept.
func TestAnAuthorizationFailureMidFetchTriesANewTokenOnce(t *testing.T) {
	waits := noSleep(t)
	h, bearers := authFlaky(1)
	c, _ := fakeServer(t, h)
	for i := 0; i < 3; i++ {
		if _, err := c.Post("tok0", qStub, nil); err != nil {
			t.Fatal(err)
		}
	}
	eq(t, len(*waits), 0)
	eq(t, *bearers, []string{"Bearer tok0", "Bearer tok0", "Bearer tok1", "Bearer tok1"})
}

func TestAnAuthorizationFailureThatStaysEndsTheFetch(t *testing.T) {
	waits := noSleep(t)
	h, _ := authFlaky(100)
	c, s := fakeServer(t, h)
	c.Post("tok0", qStub, nil)
	_, err := c.Post("tok0", qStub, nil)
	eq(t, apiErr(t, err), "fetch failed: Authorization failed")
	c.Post("tok0", qStub, nil) // and no second new token
	eq(t, len(*waits), 0)
	eq(t, s.n(), 1+2+1+1+1) // the first; refused, and again with the new token; the cost check, the token; the third
}

// The very first query refused: a missing permission, nothing to wait for.
func TestAnAuthorizationFailureAtTheStartFailsAtOnce(t *testing.T) {
	waits := noSleep(t)
	c, s := fakeServer(t, reply(200, `{"errors":[{"message":"Authorization failed"}],"data":null}`))
	if _, err := c.Post("tok0", qStub, nil); err == nil {
		t.Fatal("no error")
	}
	eq(t, len(*waits), 0)
	eq(t, s.n(), 1)
}

// No test may really wait for the rate limit: one that would, without noSleep, fails at once instead of hanging.
func init() { sleep = func(d time.Duration) { panic(fmt.Sprintf("a test slept %v: use noSleep", d)) } }
