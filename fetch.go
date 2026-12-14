package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The GraphQL queries (checked by TestQueriesSelectWhatTheServerNeeds). Every paginated selection sets its
// page size explicitly: roomData, lensTagsPaginated and deviceSearch default to 10 server-side.
const (
	QTenant = `query Q($tid: ID!) { tenant(id: $tid) { id name deviceCount memberCount region { id } } }`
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
	QDevices      = `query Q($tok: String, $region: String!) { deviceSearch(params: {pageSize: 100, nextToken: $tok}, region: $region) { error pageInfo { hasNextPage nextToken totalCount } edges { node { id name hardwareFamily hardwareModel model { hardwareFamily { policyFamilyId } } site { id } room { id } lensTags { id } containers { id } groupMembership user { id: user_id } } } } }`
	QPolicies     = `query Q($tid: String!, $scope: PolicyDeploymentScope!) { getPolicies(tenantId: $tid, policyScope: $scope) { policyId name deviceId siteId groupId deviceModel policyFamilyId policyType policyDeploymentScope configurationAttributes { name currentValue paramArray { currentValue } param2DArray { currentValue } } } }`
	QDeviceGroups = `query Q($tid: String!, $cursor: Cursor) {
  groups(tenantId: $tid, params: {limit: 100, cursor: $cursor}) {
    total pageInfo { hasNextPage endCursor }
    edges { node { id name deviceCount } } } }`
	QUsers = `query Q($tid: ID!, $tids: String!, $cursor: Cursor) { tenant(id: $tid) {
  users(first: 100, after: $cursor) {
    count pageInfo { hasNextPage endCursor }
    edges { node { user_id name email groups(tenantId: $tids) { id } } } } } }`
	QUserGroups = `query Q($tid: String!) { userGroupsForTenant(tenantId: $tid) { id name description source policies { id name type priority } } }`
	// The files on the Lens resource page (not their contents): after is an offset, not a cursor.
	QResourceFiles = `query Q($tid: String, $after: Int) { getAllResourceFiles(tenantId: $tid, first: 100, after: $after) {
  total pageInfo { hasNextPage } edges { node { fileName fileSize uploadedBy uploadedTime } } } }`
)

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
		data, err := c.Post(token, doc, vars)
		if err != nil {
			return nil, err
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
		data, err := c.Post(token, QDevices, map[string]any{"tok": tok, "region": region})
		if err != nil {
			return nil, nil, err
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

// policies makes one getPolicies call per scope, joined; a policyId seen under an earlier scope is kept once.
func (c *Client) policies(token string, p Progress) ([]any, error) {
	out, seen := []any{}, map[string]bool{}
	for i, scope := range PolicyScopes {
		p("policies", i, len(PolicyScopes))
		data, err := c.Post(token, QPolicies, map[string]any{"tid": c.Cfg.TenantID, "scope": scope})
		if err != nil {
			return nil, err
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
			return nil, false, err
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
	token, err := c.FetchToken()
	if err != nil {
		return nil, err
	}
	tid := c.Cfg.TenantID
	p("tenant", 0, 1)
	data, err := c.Post(token, QTenant, map[string]any{"tid": tid})
	if err != nil {
		return nil, err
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
	users, err := c.cursorPages(token, p, "users", QUsers, []string{"tenant", "users"}, nil, map[string]any{"tids": tid})
	if err != nil {
		return nil, err
	}
	t["users"] = users
	p("user_groups", 0, 1)
	if data, err = c.Post(token, QUserGroups, map[string]any{"tid": tid}); err != nil {
		return nil, err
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
	// tenant.users can return fewer users than tenant.memberCount (live 2026-12-03: 2 of 4). That marks Users "?"
	// rather than aborting; a device assigned to a user it hid shows that user as "(not in snapshot)".
	mc, _ := tenant.Get("memberCount")
	n, ok := mc.(json.Number)
	complete["users"] = ok && isInt(n) && string(n) == strconv.Itoa(len(users))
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
