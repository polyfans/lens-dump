package main

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Users are personal data and never asked for: not the list, not a device's user, not who uploaded a file
// (TestNoRequestAsksForUsers).
//
// The GraphQL queries (checked by TestQueriesSelectWhatTheServerNeeds). Every paginated selection sets its
// page size explicitly: roomData, lensTagsPaginated and deviceSearch default to 10 server-side.
const (
	QTenant = `query Q($tid: ID!) { tenant(id: $tid) { id name deviceCount region { id } } }`
	QSites  = `query Q($tid: ID!, $cursor: Cursor! = "0") { tenant(id: $tid) {
  sites(first: 100, after: $cursor) {
    pageInfo { hasNextPage endCursor }
    edges { node { id name deviceCount roomCount tags { id } } } } } }`
	QRooms = `query Q($tid: ID!, $cursor: Cursor) { tenant(id: $tid) {
  roomData(params: {limit: 100, cursor: $cursor}) {
    total pageInfo { hasNextPage endCursor }
    edges { node { id name deviceCount site { id } tags { id } } } } } }`
	QTags = `query Q($tid: ID!, $cursor: Cursor) { tenant(id: $tid) {
  lensTagsPaginated(params: {limit: 100, cursor: $cursor}) {
    total pageInfo { hasNextPage endCursor }
    edges { node { id name deviceCount siteCount roomCount } } } } }`
	QPolicies     = `query Q($tid: String!, $scope: PolicyDeploymentScope!) { getPolicies(tenantId: $tid, policyScope: $scope) { policyId name deviceId siteId groupId deviceModel policyFamilyId policyType policyDeploymentScope configurationAttributes { name currentValue paramArray { currentValue } param2DArray { currentValue } } } }`
	QDeviceGroups = `query Q($tid: String!, $cursor: Cursor) {
  groups(tenantId: $tid, params: {limit: 100, cursor: $cursor}) {
    total pageInfo { hasNextPage endCursor }
    edges { node { id name deviceCount } } } }`
	QUserGroups = `query Q($tid: String!) { userGroupsForTenant(tenantId: $tid) { id name description source policies { id name type priority } } }`
	// The files on the Lens resource page (not their contents): after is an offset, not a cursor.
	QResourceFiles = `query Q($tid: String, $after: Int) { getAllResourceFiles(tenantId: $tid, first: 100, after: $after) {
  total pageInfo { hasNextPage } edges { node { fileName fileSize uploadedTime } } } }`
)

// deviceUnits is what is read of a device besides its id, in parts that can be asked for alone: when the API
// refuses a device, the parts are tried one by one and the refused ones left out.
var deviceUnits = []string{"name hardwareFamily hardwareModel", "model { hardwareFamily { policyFamilyId } }", "site { id }",
	"room { id }", "lensTags { id }", "containers { id }", "groupMembership"}

func deviceFields(units []string) string { return strings.Join(append([]string{"id"}, units...), " ") }

// QDevices pages the devices; QDevice reads one by id, the same fields (identical rows, checked live 2026-12-18).
var QDevices = devicesQuery(deviceFields(deviceUnits))

func devicesQuery(fields string) string {
	return `query Q($tok: String, $region: String!) { deviceSearch(params: {pageSize: 100, nextToken: $tok}, region: $region) { error pageInfo { hasNextPage nextToken totalCount } edges { node { ` + fields + ` } } } }`
}

func deviceQuery(units []string) string {
	return `query Q($id: String!) { device(id: $id) { ` + deviceFields(units) + ` } }`
}

// PolicyScopes: getPolicies answers one scope per call. The whole PolicyDeploymentScope enum as introspected
// on 2026-12-03; a value added server-side would go unfetched.
var PolicyScopes = []string{"DEVICE", "DEVICE_MODEL", "GLOBAL", "SITE", "FAMILY_SITE", "GROUP", "FAMILY_GROUP", "FAMILY_MODEL", "EXTERNAL_DEVICE"}

// Progress reports a stage's rows so far; total is the server's raw count, nil when unknown.
type Progress func(stage string, done int, total any)

func fetchFail(detail string) *ApiError { return &ApiError{"fetch failed: " + detail} }

// dig walks path through nested objects; anything not an object on the way, and a final null, is a
// stage-named ApiError.
func dig(v any, path ...string) (any, error) {
	p := strings.Join(path, ".")
	cur := v
	for _, k := range path {
		o, ok := cur.(Obj)
		if !ok {
			return nil, fetchFail("response missing " + p)
		}
		if cur, ok = o.Get(k); !ok {
			return nil, fetchFail("response missing " + p)
		}
	}
	if cur == nil {
		return nil, fetchFail("response had null " + p)
	}
	return cur, nil
}

func digObj(v any, path ...string) (Obj, error) {
	cur, err := dig(v, path...)
	if err != nil {
		return nil, err
	}
	o, ok := cur.(Obj)
	if !ok {
		return nil, fetchFail("response " + strings.Join(path, ".") + " was not an object")
	}
	return o, nil
}

func digList(v any, path ...string) ([]any, error) {
	cur, err := dig(v, path...)
	if err != nil {
		return nil, err
	}
	l, ok := cur.([]any)
	if !ok {
		return nil, fetchFail("response " + strings.Join(path, ".") + " was not a list")
	}
	return l, nil
}

func nodes(conn Obj, what string) ([]any, error) {
	edges, err := digList(conn, "edges")
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(edges))
	for _, e := range edges {
		eo, _ := e.(Obj)
		n, _ := eo.Get("node")
		if _, ok := n.(Obj); !ok {
			return nil, fetchFail(what + " edges were not a list of {node}")
		}
		out = append(out, n)
	}
	return out, nil
}

// isInt reports whether a JSON number is an integer, which is what Python's json makes an int.
func isInt(n json.Number) bool { return !strings.ContainsAny(string(n), ".eE") }

// cursorKey tags a cursor with its type so 0 and "0" stay distinct; ok is false for anything but a
// string or integer.
func cursorKey(c any) (string, bool) {
	switch x := c.(type) {
	case nil:
		return "nil", true
	case string:
		return "s:" + x, true
	case json.Number:
		return "n:" + string(x), isInt(x)
	}
	return "", false
}

// next is the next cursor, or done; hasNextPage with no cursor is an error, never a stop. seen holds every
// cursor already sent: a server that hands one back (immediately or in an A/B/A cycle) would loop forever.
func next(info Obj, key string, seen map[string]bool, what string) (any, bool, error) {
	if more, _ := info.Get("hasNextPage"); !truthy(more) {
		return nil, true, nil
	}
	nxt, _ := info.Get(key)
	// Not "if empty": an opaque cursor serialised as the integer 0 is valid.
	if nxt == nil || nxt == "" {
		return nil, false, fetchFail(fmt.Sprintf("%s: hasNextPage is true but %s is null", what, key))
	}
	k, ok := cursorKey(nxt)
	if !ok {
		return nil, false, fetchFail(fmt.Sprintf("%s: %s was not a string or integer", what, key))
	}
	if seen[k] {
		return nil, false, fetchFail(fmt.Sprintf("%s: hasNextPage is true but %s did not advance", what, key))
	}
	seen[k] = true
	return nxt, false, nil
}

// inStage names the stage a request failed in ("fetch failed: policies (GLOBAL): Authorization failed"): an API
// client can lack the permission for one stage only, and the bare server message does not say which.
func inStage(stage string, err error) error {
	if rest, ok := strings.CutPrefix(err.Error(), "fetch failed: "); ok {
		return &ApiError{"fetch failed: " + stage + ": " + rest}
	}
	return err
}

// cursorPages pages the connection at path by cursor, starting at first; extra adds variables beyond tid and
// cursor.
func (c *Client) cursorPages(token string, p Progress, stage, doc string, path []string, first any, extra map[string]any) ([]any, error) {
	out, cursor := []any{}, first
	var total any
	k, _ := cursorKey(first)
	seen := map[string]bool{k: true}
	for {
		p(stage, len(out), total)
		vars := map[string]any{"tid": c.Cfg.TenantID, "cursor": cursor}
		for k, v := range extra {
			vars[k] = v
		}
		gen := c.sizeGen
		data, err := c.Post(token, doc, vars)
		if err != nil {
			return nil, inStage(stage, err)
		}
		if c.sizeGen != gen && len(out) > 0 { // the page size changed mid-way: a cursor may not survive that
			out, cursor, seen = []any{}, first, map[string]bool{k: true}
			continue
		}
		conn, err := digObj(data, path...)
		if err != nil {
			return nil, err
		}
		ns, err := nodes(conn, stage)
		if err != nil {
			return nil, err
		}
		out = append(out, ns...)
		if t, _ := conn.Get("total"); t != nil {
			total = t
		}
		info, err := digObj(conn, "pageInfo")
		if err != nil {
			return nil, err
		}
		var done bool
		if cursor, done, err = next(info, "endCursor", seen, stage); err != nil || done {
			return out, err
		}
	}
}

// devicePages pages deviceSearch in region by opaque nextToken; it returns the nodes and totalCount.
func (c *Client) devicePages(token string, p Progress, region string) ([]any, any, error) {
	out := []any{}
	var tok, total any
	seen := map[string]bool{"nil": true}
	for {
		p("devices", len(out), total)
		gen := c.sizeGen
		vars := map[string]any{"tok": tok, "region": region}
		data, err := c.Post(token, QDevices, vars)
		if c.sizeGen != gen && tok != nil {
			// The page size was halved mid-way. A token only works with the page size it came from: with another
			// the API answers an empty last page and no error (seen live 2026-12-18). Start over.
			out, tok, seen = []any{}, nil, map[string]bool{"nil": true}
			continue
		}
		var byID []any
		if err != nil && authFail.MatchString(err.Error()) {
			// One device the client may not read refuses the whole page: read its devices one by one.
			if data, byID, err = c.devicesOneByOne(token, vars, err); err != nil {
				return nil, nil, inStage("devices", err)
			}
		}
		if err != nil {
			return nil, nil, inStage("devices", err)
		}
		conn, err := digObj(data, "deviceSearch")
		if err != nil {
			return nil, nil, err
		}
		if e, _ := conn.Get("error"); e != nil { // a failed page, even if edges came back with it
			shown := "(" + pyStr(e) + ")"
			if e == "" {
				shown = "(empty string)"
			}
			return nil, nil, c.fail("fetch failed", "devices: deviceSearch returned an error field "+shown, token)
		}
		ns, err := nodes(conn, "devices")
		if err != nil {
			return nil, nil, err
		}
		if byID != nil {
			ns = byID
		}
		out = append(out, ns...)
		info, err := digObj(conn, "pageInfo")
		if err != nil {
			return nil, nil, err
		}
		if t, _ := info.Get("totalCount"); t != nil {
			total = t
		}
		var done bool
		if tok, done, err = next(info, "nextToken", seen, "devices"); err != nil || done {
			return out, total, err
		}
	}
}

// devicesOneByOne reads the devices of a refused page one by one. The page is asked for again with the same
// token and page size but ids only (that works: the token is bound to the page size, not to the fields), then
// each device by its id. A device the API refuses is tried part by part: what is refused is left out, logged and
// named in Refused. It returns the ids-only page (for its pageInfo) and the rows; refused is the page's error.
func (c *Client) devicesOneByOne(token string, vars map[string]any, refused error) (Obj, []any, error) {
	doc := QDevices
	if d, ok := c.smaller[doc]; ok {
		doc = d
	}
	step := c.step
	defer func() { c.step = step }()
	c.step = step + ", ids only"
	data, err := c.Post(token, strings.Replace(doc, deviceFields(deviceUnits), "id", 1), vars)
	if err != nil {
		return nil, nil, refused // not one device: the page itself is refused
	}
	conn, err := digObj(data, "deviceSearch")
	if err != nil {
		return nil, nil, err
	}
	idRows, err := nodes(conn, "devices")
	if err != nil {
		return nil, nil, err
	}
	c.say(0, fmt.Sprintf("%s; reading the %d devices of this page one by one", strings.TrimPrefix(refused.Error(), "fetch failed: "), len(idRows)))
	read := func(id any, units []string) (any, error) {
		d, err := c.Post(token, deviceQuery(units), map[string]any{"id": id})
		if err != nil {
			return nil, err
		}
		return dig(d, "device")
	}
	rows := []any{}
	for _, r := range idRows {
		id, _ := r.(Obj).Get("id")
		c.step = "device by id"
		row, err := read(id, deviceUnits)
		if err == nil {
			rows = append(rows, row)
			continue
		}
		if !authFail.MatchString(err.Error()) {
			return nil, nil, err
		}
		if _, err := read(id, nil); err != nil {
			c.refuse(fmt.Sprintf("device %s: not readable (%s); left out", pyStr(id), strings.TrimPrefix(err.Error(), "fetch failed: ")))
			continue
		}
		var ok, bad []string
		for _, u := range deviceUnits {
			if _, err := read(id, []string{u}); err != nil {
				bad = append(bad, u)
			} else {
				ok = append(ok, u)
			}
		}
		row, err = read(id, ok)
		if err != nil {
			c.refuse(fmt.Sprintf("device %s: not readable as a whole (%s); left out", pyStr(id), strings.TrimPrefix(err.Error(), "fetch failed: ")))
			continue
		}
		c.refuse(fmt.Sprintf("device %s: refused: %s; read without", pyStr(id), strings.Join(bad, ", ")))
		rows = append(rows, row)
	}
	return data, rows, nil
}

// refuse notes a device the API refused: in the log, on the console and for the completeness of Devices.
func (c *Client) refuse(what string) {
	c.Refused = append(c.Refused, what)
	c.say(0, what)
}

// policies makes one getPolicies call per scope, joined; a policyId seen under an earlier scope is kept once.
func (c *Client) policies(token string, p Progress) ([]any, error) {
	out, seen := []any{}, map[string]bool{}
	for i, scope := range PolicyScopes {
		p("policies", i, len(PolicyScopes))
		data, err := c.Post(token, QPolicies, map[string]any{"tid": c.Cfg.TenantID, "scope": scope})
		if err != nil {
			return nil, inStage("policies ("+scope+")", err)
		}
		rows, err := digList(data, "getPolicies")
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			o, ok := r.(Obj)
			if !ok {
				return nil, fetchFail(fmt.Sprintf("policies (%s): getPolicies returned a non-object row", scope))
			}
			id, _ := o.Get("policyId")
			k := "null"
			if id != nil { // policyId is nullable; nameless rows are never merged
				k = compactJSON(id)
				if seen[k] {
					continue
				}
				seen[k] = true
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// resourceFiles pages getAllResourceFiles by offset; complete when the rows add up to its total.
func (c *Client) resourceFiles(token string, p Progress) ([]any, bool, error) {
	out := []any{}
	var total any
	for {
		p("resource_files", len(out), total)
		data, err := c.Post(token, QResourceFiles, map[string]any{"tid": c.Cfg.TenantID, "after": len(out)})
		if err != nil {
			return nil, false, inStage("resource_files", err)
		}
		conn, err := digObj(data, "getAllResourceFiles")
		if err != nil {
			return nil, false, err
		}
		ns, err := nodes(conn, "resource_files")
		if err != nil {
			return nil, false, err
		}
		out = append(out, ns...)
		total, _ = conn.Get("total")
		info, err := digObj(conn, "pageInfo")
		if err != nil {
			return nil, false, err
		}
		if more, _ := info.Get("hasNextPage"); !truthy(more) {
			return out, pyEqual(total, json.Number(strconv.Itoa(len(out)))), nil
		}
		if len(ns) == 0 {
			return nil, false, fetchFail("resource_files: hasNextPage is true but the page was empty")
		}
	}
}

// scrubSettings keeps of every policy setting its name and, where a value refers to a resource file, that file's
// name; every other value, and a list left empty, is dropped. Settings can hold passwords and keys, and a
// snapshot is sent to people.
func scrubSettings(policies, files []any) {
	var names []string
	for _, f := range files {
		fo, _ := f.(Obj)
		if n, ok := fo.Get("fileName"); ok {
			if s, ok := n.(string); ok && s != "" {
				names = append(names, s)
			}
		}
	}
	file := func(o Obj) any {
		v, _ := o.Get("currentValue")
		if s, ok := v.(string); ok && s != "" {
			for _, n := range names {
				if namesFile(s, n) {
					return n
				}
			}
		}
		return nil
	}
	for _, p := range policies {
		po, _ := p.(Obj)
		attrs, _ := po.Get("configurationAttributes")
		l, _ := attrs.([]any)
		for i, a := range l {
			ao, _ := a.(Obj)
			out := Obj{}
			if n, ok := ao.Get("name"); ok {
				out = append(out, Field{"name", n})
			}
			if n := file(ao); n != nil {
				out = append(out, Field{"currentValue", n})
			}
			for _, k := range []string{"paramArray", "param2DArray"} {
				items, _ := ao.Get(k)
				il, _ := items.([]any)
				kept := []any{}
				for _, it := range il {
					io, _ := it.(Obj)
					if n := file(io); n != nil {
						kept = append(kept, Obj{{"currentValue", n}})
					}
				}
				if len(kept) > 0 {
					out = append(out, Field{k, kept})
				}
			}
			l[i] = out
		}
	}
}

func (c *Client) FetchAll(p Progress, allowCountMismatch bool) (*Snapshot, error) {
	if p == nil {
		p = func(string, int, any) {}
	}
	c.logf("lens-dump %s on %s/%s, started %s UTC, insecure=%v, proxy=%v", version, runtime.GOOS, runtime.GOARCH,
		time.Now().UTC().Format("2006-01-02"), c.Cfg.Insecure, c.usesProxy())
	show := p
	p = func(stage string, done int, total any) { // the progress line names the request in the log too
		t := "?"
		if total != nil {
			t = pyStr(total)
		}
		c.step = fmt.Sprintf("%s %d/%s", stage, done, t)
		show(stage, done, total)
	}
	token, err := c.FetchToken()
	if err != nil {
		return nil, err
	}
	tid := c.Cfg.TenantID
	p("tenant", 0, 1)
	data, err := c.Post(token, QTenant, map[string]any{"tid": tid})
	if err != nil {
		return nil, inStage("tenant", err)
	}
	tenant, err := digObj(data, "tenant")
	if err != nil {
		return nil, err
	}
	reg, _ := tenant.Get("region")
	ro, _ := reg.(Obj)
	rid, _ := ro.Get("id")
	region, _ := rid.(string)
	if region == "" {
		return nil, fetchFail("tenant.region.id is missing; without it deviceSearch reads US-1 only")
	}
	t := map[string]any{}
	// Tenant.sites(after:) is Cursor!, its own default is "0"
	if t["sites"], err = c.cursorPages(token, p, "sites", QSites, []string{"tenant", "sites"}, "0", nil); err != nil {
		return nil, err
	}
	if t["rooms"], err = c.cursorPages(token, p, "rooms", QRooms, []string{"tenant", "roomData"}, nil, nil); err != nil {
		return nil, err
	}
	if t["tags"], err = c.cursorPages(token, p, "tags", QTags, []string{"tenant", "lensTagsPaginated"}, nil, nil); err != nil {
		return nil, err
	}
	devices, total, err := c.devicePages(token, p, region)
	if err != nil {
		return nil, err
	}
	t["devices"] = devices
	if t["policies"], err = c.policies(token, p); err != nil {
		return nil, err
	}
	if t["device_groups"], err = c.cursorPages(token, p, "device_groups", QDeviceGroups, []string{"groups"}, nil, nil); err != nil {
		return nil, err
	}
	p("user_groups", 0, 1)
	if data, err = c.Post(token, QUserGroups, map[string]any{"tid": tid}); err != nil {
		return nil, inStage("user_groups", err)
	}
	if t["user_groups"], err = digList(data, "userGroupsForTenant"); err != nil {
		return nil, err
	}
	files, filesComplete, err := c.resourceFiles(token, p)
	if err != nil {
		return nil, err
	}
	t["resource_files"] = files
	scrubSettings(t["policies"].([]any), files)
	complete := map[string]bool{}
	for _, s := range Stages {
		complete[s] = true
	}
	complete["resource_files"] = filesComplete
	// getPolicies and userGroupsForTenant offer no pagination, so completeness cannot be shown
	complete["policies"], complete["user_groups"] = false, false
	if len(c.Refused) > 0 {
		complete["devices"] = false
	}
	dc, _ := tenant.Get("deviceCount")
	if total == nil || !pyEqual(dc, total) { // no total reported proves nothing, even against a null deviceCount
		if !allowCountMismatch {
			return nil, fetchFail(fmt.Sprintf("tenant reports %s devices but deviceSearch reports %s; "+
				"check that the credentials cover the whole tenant", pyStr(dc), pyStr(total)))
		}
		complete["devices"] = false
	}
	s := &Snapshot{Tenant: tenant, Tables: t}
	for _, st := range Stages {
		s.Complete = append(s.Complete, Field{st, complete[st]})
	}
	return s, nil
}

// pyEqual is Python's == for two decoded JSON scalars (numbers by value).
func pyEqual(a, b any) bool {
	an, aok := a.(json.Number)
	bn, bok := b.(json.Number)
	if aok && bok {
		af, err1 := an.Float64()
		bf, err2 := bn.Float64()
		return err1 == nil && err2 == nil && af == bf
	}
	if aok || bok {
		return false
	}
	return compactJSON(a) == compactJSON(b)
}
