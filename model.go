package main

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// PluralToType maps each snapshot table to its record type, in table order.
var PluralToType = [][2]string{{"sites", "Site"}, {"rooms", "Room"}, {"tags", "Tag"}, {"devices", "Device"},
	{"policies", "Policy"}, {"device_groups", "DeviceGroup"}, {"users", "User"}, {"user_groups", "UserGroup"},
	{"resource_files", "ResourceFile"}}

// IDField is the field holding a record's own id, where it is not "id".
var IDField = map[string]string{"Policy": "policyId", "User": "user_id", "ResourceFile": "fileName"}

func Key(typ, id string) string { return typ + ":" + id }

type Record struct {
	ID, Type, Name string
	Raw            Obj
}

type Edge struct{ Src, Dst, Field string }

type Reached struct {
	Key    string
	Record *Record // nil exactly when Key names no loaded record (a dangling reference)
	Hop    int     // shortest number of edges from the starting record
	// distinct sorted labels: the edge's field if it touches the selected record, else "via <intermediate
	// type>"; a back-edge (see walk) adds none
	Routes []string
}

type Graph struct {
	Records     map[string]*Record
	Keys        []string // insertion order: table order, then row order
	Deps, Rdeps map[string][]Edge
	Complete    map[string]bool
	Tenant      Obj // {id, name, ...} as fetched: what the page names the data source with
	// Every device model of the tenant (Device.hardwareModel, Policy.deviceModel), and the family of the
	// tenant's devices of a model (the lowest device key's): built once, PolicyModel and PolicyFamily read them.
	models      []string
	modelFamily map[string]string
}

// How an edge field holds its target ids.
const (
	refOne    = iota // a nullable {id} object
	refList          // a list of {id} objects
	refPlain         // a list of plain id strings
	refScalar        // a plain id, empty or null for none
)

type edgeRule struct {
	src  string
	kind int
	dst  string
	fld  string
}

var edgeRules = []edgeRule{
	{"Device", refOne, "Site", "site"},
	{"Device", refOne, "Room", "room"},
	{"Device", refList, "Tag", "lensTags"},
	{"Device", refList, "Device", "containers"},
	{"Device", refPlain, "DeviceGroup", "groupMembership"},
	{"Device", refOne, "User", "user"},
	{"Room", refOne, "Site", "site"},
	{"Room", refList, "Tag", "tags"},
	{"Site", refList, "Tag", "tags"},
	{"Policy", refScalar, "Device", "deviceId"},
	{"Policy", refScalar, "Site", "siteId"},
	{"Policy", refScalar, "DeviceGroup", "groupId"},
	{"User", refList, "UserGroup", "groups"},
}

// RefTypes is the type each (record type, field) points at; lets the page resolve a reference without
// re-stating the table.
var RefTypes = map[[2]string]string{}

// DependentTypes: the types that can hold an edge pointing at a type, the only ones that could depend on it.
var DependentTypes = map[string]map[string]bool{}

func init() {
	for _, pt := range PluralToType {
		DependentTypes[pt[1]] = map[string]bool{}
	}
	for _, r := range edgeRules {
		RefTypes[[2]string{r.src, r.fld}] = r.dst
		DependentTypes[r.dst][r.src] = true
	}
	DependentTypes["ResourceFile"]["Policy"] = true // fileEdges: by file name, not in RefTypes
	DependentTypes["UserGroup"]["Policy"] = true    // a user group's policies: BuildGraph, not in RefTypes
}

// settingValues is every value a policy's settings hold, with the setting's name: plain, list and table values.
func settingValues(raw Obj) [][2]string {
	var out [][2]string
	attrs, _ := raw.Get("configurationAttributes")
	l, _ := attrs.([]any)
	for _, a := range l {
		ao, _ := a.(Obj)
		nv, _ := ao.Get("name")
		name := pyStr(nv)
		add := func(o Obj) {
			if v, ok := o.Get("currentValue"); ok {
				if s, ok := v.(string); ok && s != "" {
					out = append(out, [2]string{name, s})
				}
			}
		}
		add(ao)
		for _, k := range []string{"paramArray", "param2DArray"} {
			items, _ := ao.Get(k)
			il, _ := items.([]any)
			for _, it := range il {
				io, _ := it.(Obj)
				add(io)
			}
		}
	}
	return out
}

// namesFile: a setting names a resource file by its file name, alone or as the last part of a path or URL
// (URL-escaped or not). Assumed, not seen: no policy on the tenant checked (2026-12-04) used a file.
func namesFile(value, file string) bool {
	if i := strings.IndexAny(value, "?#"); i >= 0 && strings.Contains(value, "/") {
		value = value[:i]
	}
	last := value[strings.LastIndex(value, "/")+1:]
	if u, err := url.PathUnescape(last); err == nil {
		last = u
	}
	return last == file
}

// Model- and family-scoped policies carry no deviceId/siteId and name their devices instead. Live tenant
// 2026-12-03: Policy.deviceModel equals Device.hardwareModel ("Edge E450"); Policy.policyFamilyId equals the
// device model's family's policyFamilyId ("Android Video Platform Group" for Studio X32 and X52), NOT the
// display Device.hardwareFamily ("Studio X Family Small"); Policy.deviceModelUuid matched no Device.model.id.
// Exact match, and only under the scope that means it: a DEVICE-scoped policy carries its device's model too
// and must not fan out. Not in RefTypes: names, not record ids.
var nameEdges = []struct {
	scope, field string
	device       func(Obj) any
}{
	{"DEVICE_MODEL", "deviceModel", func(r Obj) any { v, _ := r.Get("hardwareModel"); return v }},
	{"FAMILY_MODEL", "policyFamilyId", policyFamily},
}

// policyFamily is Device.model.hardwareFamily.policyFamilyId; any null or non-object link yields nil.
func policyFamily(r Obj) any {
	m, _ := r.Get("model")
	mo, _ := m.(Obj)
	f, _ := mo.Get("hardwareFamily")
	fo, _ := f.(Obj)
	v, _ := fo.Get("policyFamilyId")
	return v
}

// idText is how a JSON id reads in a record key: strings as they are, numbers as their text.
func idText(v any) string { return pyStr(v) }

func (r edgeRule) ids(raw Obj) ([]string, error) {
	v, _ := raw.Get(r.fld)
	if !truthy(v) {
		return nil, nil
	}
	noID := fmt.Errorf("%s.%s has a reference with no id", r.src, r.fld)
	refID := func(x any) (string, error) {
		o, ok := x.(Obj)
		if !ok {
			return "", noID
		}
		id, ok := o.Get("id")
		if !ok {
			return "", noID
		}
		return idText(id), nil
	}
	switch r.kind {
	case refOne:
		id, err := refID(v)
		return []string{id}, err
	case refScalar:
		return []string{idText(v)}, nil
	}
	l, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s.%s is not a list", r.src, r.fld)
	}
	out := make([]string, 0, len(l))
	for _, x := range l {
		id := idText(x)
		if r.kind == refList {
			var err error
			if id, err = refID(x); err != nil {
				return nil, err
			}
		}
		out = append(out, id)
	}
	return out, nil
}

// add makes raw a record of type typ, its id in field idf, and returns its key. One rule for null, missing and
// duplicate ids: never let a record replace another. The first keeps the plain key (edges reference it); later
// ones get "#2", "#3", ...
func (g *Graph) add(typ string, raw Obj, idf string) string {
	v, _ := raw.Get(idf)
	rid := "<no id>" // Policy.policyId is nullable in the schema
	if v != nil {
		rid = idText(v)
	}
	base := rid
	for n := 2; g.Records[Key(typ, rid)] != nil; n++ {
		rid = fmt.Sprintf("%s#%d", base, n)
	}
	name := rid
	if nv, _ := raw.Get("name"); truthy(nv) {
		name = pyStr(nv)
	}
	k := Key(typ, rid)
	g.Records[k] = &Record{rid, typ, name, raw}
	g.Keys = append(g.Keys, k)
	g.Deps[k], g.Rdeps[k] = []Edge{}, []Edge{}
	return k
}

func (g *Graph) indexModels() {
	g.modelFamily = map[string]string{}
	seen, famKey := map[string]bool{}, map[string]string{}
	for _, k := range g.Keys {
		r := g.Records[k]
		m := text(r.Raw, map[string]string{"Device": "hardwareModel", "Policy": "deviceModel"}[r.Type])
		if m == "" {
			continue
		}
		if !seen[m] {
			seen[m] = true
			g.models = append(g.models, m)
		}
		if f := deviceFamily(r); r.Type == "Device" && f != "" && (famKey[m] == "" || k < famKey[m]) {
			famKey[m], g.modelFamily[m] = k, f
		}
	}
}

func BuildGraph(s *Snapshot) (*Graph, error) {
	g := &Graph{Records: map[string]*Record{}, Deps: map[string][]Edge{}, Rdeps: map[string][]Edge{}}
	for _, pt := range PluralToType {
		plural, typ := pt[0], pt[1]
		rows, ok := s.Tables[plural].([]any)
		if !ok {
			return nil, fmt.Errorf("%s is not a list", plural)
		}
		idf := IDField[typ]
		if idf == "" {
			idf = "id"
		}
		for _, row := range rows {
			raw, ok := row.(Obj)
			if !ok {
				return nil, fmt.Errorf("a row in %s is not an object", plural)
			}
			g.add(typ, raw, idf)
		}
	}
	// A user group's policies come only on it (live 2026-12-13: userGroupsForTenant.policies, type "user_group";
	// getPolicies never returns them): each is a Policy of its own, applying to the user group that holds it.
	for _, k := range slices.Clone(g.Keys) {
		ug := g.Records[k]
		if ug.Type != "UserGroup" {
			continue
		}
		v, _ := ug.Raw.Get("policies")
		if !truthy(v) {
			continue
		}
		l, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("UserGroup.policies is not a list")
		}
		for _, x := range l {
			raw, ok := x.(Obj)
			if !ok {
				return nil, fmt.Errorf("a policy of user group %s is not an object", ug.ID)
			}
			pk := g.add("Policy", raw, "id")
			e := Edge{pk, k, "policies"}
			g.Deps[pk] = append(g.Deps[pk], e)
			g.Rdeps[k] = append(g.Rdeps[k], e)
		}
	}
	g.indexModels()
	for _, k := range g.Keys {
		rec := g.Records[k]
		for _, r := range edgeRules {
			if rec.Type != r.src {
				continue
			}
			ids, err := r.ids(rec.Raw)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				e := Edge{k, Key(r.dst, id), r.fld}
				g.Deps[k] = append(g.Deps[k], e)
				// A dangling dst stays in Deps only: Rdeps is total over records, not over targets.
				if _, ok := g.Rdeps[e.Dst]; ok {
					g.Rdeps[e.Dst] = append(g.Rdeps[e.Dst], e)
				}
			}
		}
	}
	// Keyed by record key, not raw id, so a device with a synthesised id is matched like any other.
	byName := map[[2]string][]string{}
	for _, k := range g.Keys {
		if rec := g.Records[k]; rec.Type == "Device" {
			for _, ne := range nameEdges {
				if v := ne.device(rec.Raw); truthy(v) {
					nk := [2]string{ne.field, compactJSON(v)}
					byName[nk] = append(byName[nk], k)
				}
			}
		}
	}
	for _, k := range g.Keys {
		rec := g.Records[k]
		if rec.Type != "Policy" {
			continue
		}
		scope, _ := rec.Raw.Get("policyDeploymentScope")
		for _, ne := range nameEdges {
			v, _ := rec.Raw.Get(ne.field)
			if scope != ne.scope || !truthy(v) {
				continue
			}
			for _, dst := range byName[[2]string{ne.field, compactJSON(v)}] {
				e := Edge{k, dst, ne.field}
				g.Deps[k] = append(g.Deps[k], e)
				g.Rdeps[dst] = append(g.Rdeps[dst], e)
			}
		}
	}
	// A GLOBAL policy names no device, site or group: assumed (none seen live) to apply to every device it fits.
	for _, k := range g.Keys {
		if p := g.Records[k]; p.Type == "Policy" && text(p.Raw, "policyDeploymentScope") == "GLOBAL" {
			for _, dk := range g.Keys {
				if d := g.Records[dk]; d.Type == "Device" && g.fits(p, d) {
					e := Edge{k, dk, "policyDeploymentScope"}
					g.Deps[k] = append(g.Deps[k], e)
					g.Rdeps[dk] = append(g.Rdeps[dk], e)
				}
			}
		}
	}
	var files []string
	for _, k := range g.Keys {
		if g.Records[k].Type == "ResourceFile" {
			files = append(files, k)
		}
	}
	for _, k := range g.Keys {
		if rec := g.Records[k]; rec.Type == "Policy" && len(files) > 0 {
			linked := map[string]bool{}
			for _, sv := range settingValues(rec.Raw) {
				for _, fk := range files {
					if !linked[fk] && namesFile(sv[1], g.Records[fk].ID) {
						linked[fk] = true
						e := Edge{k, fk, sv[0]}
						g.Deps[k] = append(g.Deps[k], e)
						g.Rdeps[fk] = append(g.Rdeps[fk], e)
					}
				}
			}
		}
	}
	if err := g.setComplete(s.Complete); err != nil {
		return nil, err
	}
	g.Tenant = append(Obj{}, s.Tenant...)
	return g, nil
}

func (g *Graph) setComplete(c Obj) error {
	given, order := map[string]any{}, []string{} // a dict: a repeated key keeps its first place and last value
	for _, f := range c {
		if _, dup := given[f.Key]; !dup {
			order = append(order, f.Key)
		}
		given[f.Key] = f.Val
	}
	known := map[string]bool{}
	var expected, missing, unknown, notBool []string
	for _, pt := range PluralToType {
		known[pt[0]] = true
		expected = append(expected, pt[0])
		if _, ok := given[pt[0]]; !ok {
			missing = append(missing, pt[0])
		}
	}
	g.Complete = map[string]bool{}
	for _, k := range order {
		if !known[k] {
			unknown = append(unknown, k)
		}
		if b, ok := given[k].(bool); ok {
			g.Complete[k] = b
		} else {
			notBool = append(notBool, pyRepr(k)+": "+pyRepr(given[k]))
		}
	}
	if len(missing)+len(unknown)+len(notBool) == 0 {
		return nil
	}
	sort.Strings(expected)
	sort.Strings(unknown)
	return fmt.Errorf("snapshot 'complete' must map exactly %s to booleans; missing %s, unknown %s, non-boolean {%s}",
		pyList(expected), pyList(missing), pyList(unknown), strings.Join(notBool, ", "))
}

// pyRepr is Python's repr of a decoded JSON scalar; containers as compact JSON.
func pyRepr(v any) string {
	if s, ok := v.(string); ok {
		return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
	}
	return pyStr(v)
}

func pyList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = pyRepr(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func (g *Graph) Counts() map[string]int {
	out := map[string]int{}
	for _, pt := range PluralToType {
		out[pt[1]] = 0
	}
	for _, r := range g.Records {
		out[r.Type]++
	}
	return out
}

func (g *Graph) IncompleteTypes() map[string]bool {
	out := map[string]bool{}
	for _, pt := range PluralToType {
		if !g.Complete[pt[0]] {
			out[pt[1]] = true
		}
	}
	return out
}

// Needs is what k depends on, transitively (forward edges only).
func (g *Graph) Needs(k string) []Reached {
	return g.walk(k, g.Deps, func(e Edge) string { return e.Dst })
}

// NeededBy is what depends on k, transitively (reverse edges only).
func (g *Graph) NeededBy(k string) []Reached {
	return g.walk(k, g.Rdeps, func(e Edge) string { return e.Src })
}

func (g *Graph) walk(start string, index map[string][]Edge, far func(Edge) string) []Reached {
	// BFS, so the first visit is the shortest hop. Label rule: see the comment at the filter below.
	hop := map[string]int{start: 0}
	labels := map[string]map[string]bool{}
	var order []string
	frontier := []string{start}
	for len(frontier) > 0 {
		var nxt []string
		for _, cur := range frontier {
			via := "via " + strings.ToLower(g.Records[cur].Type)
			for _, e := range index[cur] {
				t := far(e)
				if t == start {
					continue
				}
				// cur is the edge's src in Needs and its dst in NeededBy: the field when the edge touches the
				// selected record, else the type of the intermediate record the walk went through.
				// A back-edge (target strictly nearer the start than cur) adds no label: it is treated as
				// implying no route.
				// Same-hop edges still count: room-1 -> site-a joins two hop-1 records and gives "via room",
				// so the test is `>=`, not `>`.
				// Accepted limitation: this cannot tell a cycle back-edge from a genuinely longer DAG route.
				// With dev-S containing dev-B containing dev-D, and S and D both on site-C, Needs(dev-S) gives
				// site-C ("site") and drops "via device". Every record keeps its shortest hop and a label;
				// telling the cases apart needs per-node ancestry, which a dependency set doesn't justify.
				h, seen := hop[t]
				if !seen || h >= hop[cur] {
					if labels[t] == nil {
						labels[t] = map[string]bool{}
						order = append(order, t)
					}
					if cur == start {
						labels[t][e.Field] = true
					} else {
						labels[t][via] = true
					}
				}
				if !seen {
					hop[t] = hop[cur] + 1
					if g.Records[t] != nil { // a dangling target has no edges to follow
						nxt = append(nxt, t)
					}
				}
			}
		}
		frontier = nxt
	}
	out := make([]Reached, 0, len(order))
	for _, t := range order {
		var rs []string
		for l := range labels[t] {
			rs = append(rs, l)
		}
		sort.Strings(rs)
		out = append(out, Reached{t, g.Records[t], hop[t], rs})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Hop != b.Hop {
			return a.Hop < b.Hop
		}
		if (a.Record == nil) != (b.Record == nil) {
			return a.Record != nil
		}
		var at, an, bt, bn string
		if a.Record != nil {
			at, an, bt, bn = a.Record.Type, a.Record.Name, b.Record.Type, b.Record.Name
		}
		if at != bt {
			return at < bt
		}
		if an != bn {
			return an < bn
		}
		return a.Key < b.Key
	})
	return out
}
