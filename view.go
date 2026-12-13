package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Plural names each type in the page, in tree order.
var Plural = [][2]string{{"Site", "Sites"}, {"Room", "Rooms"}, {"Tag", "Tags"}, {"Device", "Devices"},
	{"Policy", "Policies"}, {"DeviceGroup", "Device groups"}, {"User", "Users"}, {"UserGroup", "User groups"},
	{"ResourceFile", "Resource files"}}

// Direction convention, the design's named anti-goal if inverted:
// ▲ the selection NEEDS this record     ▼ this record NEEDS the selection
const Legend = "● selection  ▲ selection needs this  ▼ this needs selection  ▽ indirectly  / filter"

const NoFamily, NoModel, NoScope = "(no family)", "(no model)", "(no scope)"

const AnyFamily, AnyModel, FamilyUnknown = "(any family)", "(any model)", "(family unknown)"

func plural(typ string) string {
	for _, p := range Plural {
		if p[0] == typ {
			return p[1]
		}
	}
	return typ
}

// CascadeGlyph is the one place that decides ▲ vs ▼ vs ▽; the tree marks and the cascades both call it.
// "needs" entries are what the selection needs (▲, any hop); anything else is a dependent: ▼ direct, ▽ deeper.
func CascadeGlyph(direction string, hop int) string {
	if direction == "needs" {
		return "▲"
	}
	if hop == 1 {
		return "▼"
	}
	return "▽"
}

// MarksFor is key -> mark for every record the selection touches. needs is written after neededBy: a
// containers cycle can put one key in both closures, and ▲ must beat ▼.
func MarksFor(selected string, needs, neededBy []Reached) map[string]string {
	m := map[string]string{}
	for _, r := range neededBy {
		m[r.Key] = CascadeGlyph("used by", r.Hop)
	}
	for _, r := range needs {
		m[r.Key] = CascadeGlyph("needs", r.Hop)
	}
	m[selected] = "●"
	return m
}

// TenantLine names the tenant and counts each type; a type that cannot prove it was fully fetched carries a
// "?", exactly like its group header.
func TenantLine(tenant Obj, counts map[string]int, incomplete map[string]bool) string {
	var parts []string
	for _, t := range []string{"Device", "Site", "Room", "Tag", "Policy", "DeviceGroup", "User", "UserGroup", "ResourceFile"} {
		if n, ok := counts[t]; ok {
			q := ""
			if incomplete[t] {
				q = "?"
			}
			parts = append(parts, fmt.Sprintf("%d%s %s", n, q, strings.ToLower(plural(t))))
		}
	}
	or := func(k string) string {
		if v, _ := tenant.Get(k); truthy(v) {
			return pyStr(v)
		}
		return "?"
	}
	return fmt.Sprintf("Tenant: %s (%s) — ", or("name"), or("id")) + strings.Join(parts, " · ")
}

func GroupHeader(typ string, count int, complete bool) string {
	q := ""
	if !complete {
		q = "?"
	}
	return fmt.Sprintf("%s (%d%s)", plural(typ), count, q)
}

func CascadeHeader(direction string, reached []Reached, incomplete map[string]bool, selectedType string) string {
	direct := 0
	for _, r := range reached {
		if r.Hop == 1 {
			direct++
		}
	}
	n := fmt.Sprint(direct)
	if direct != len(reached) {
		n = fmt.Sprintf("%d direct, %d total", direct, len(reached))
	}
	arrow := "▼"
	if direction == "needs" {
		arrow = "▲"
	}
	out := fmt.Sprintf("%s %s (%s)", arrow, direction, n)
	// An empty or short "used by" can be a lie: a record of a type that was not fully loaded may depend on the
	// selection, directly or through any record reached (getPolicies can never prove completeness, and policies
	// are the only dependents of a Device or Site). So check the selection's type and every reached type.
	flag := false
	types := map[string]bool{selectedType: true}
	for _, r := range reached {
		if r.Record != nil {
			flag = flag || incomplete[r.Record.Type]
			types[r.Record.Type] = true
		}
	}
	if direction == "used by" {
		for t := range types {
			for dep := range DependentTypes[t] {
				flag = flag || incomplete[dep]
			}
		}
	}
	if flag {
		out += " — may be incomplete"
	}
	return out
}

// IsSynthetic is true when BuildGraph disambiguated the id: what the record itself holds differs from r.ID.
func IsSynthetic(r *Record) bool {
	f := IDField[r.Type]
	if f == "" {
		f = "id"
	}
	v, ok := r.Raw.Get(f)
	if !ok { // a user group's policy has "id", not "policyId"
		v, _ = r.Raw.Get("id")
	}
	return v == nil || idText(v) != r.ID
}

// ref names a referenced record with its id beside it, the way the cascades name a record.
func ref(id any, dstType string, records map[string]*Record) string {
	t := idText(id)
	rec := records[Key(dstType, t)]
	switch {
	case rec == nil:
		return t + " (not in snapshot)" // dangling: shown, not dropped
	case rec.Name == t:
		return t
	}
	return rec.Name + " (" + t + ")"
}

func isIDRef(v any) bool {
	o, ok := v.(Obj)
	return ok && len(o) == 1 && o[0].Key == "id"
}

func show(v any, dstType string, records map[string]*Record) string {
	if v == nil || v == "" {
		return "—" // an absent reference is information, so it is shown rather than skipped
	}
	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			return "—"
		}
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = show(e, dstType, records)
		}
		return strings.Join(parts, ", ")
	case Obj:
		if len(x) == 0 {
			return "—"
		}
		if isIDRef(x) {
			if dstType != "" {
				return ref(x[0].Val, dstType, records)
			}
			return idText(x[0].Val)
		}
	case string:
		if dstType != "" { // Policy.deviceId / siteId are plain id strings
			return ref(x, dstType, records)
		}
	}
	return pyStr(v)
}

// flat is (dotted field, value) pairs: a nested object that is not an {id} reference becomes one row per leaf.
func flat(raw Obj, prefix string, out []Field) []Field {
	for _, f := range raw {
		if o, ok := f.Val.(Obj); ok && len(o) > 0 && !isIDRef(o) {
			out = flat(o, prefix+f.Key+".", out)
		} else {
			out = append(out, Field{prefix + f.Key, f.Val})
		}
	}
	return out
}

// DetailRows are the field/value rows of the detail pane, in the API's field order.
func DetailRows(r *Record, records map[string]*Record) [][2]string {
	var rows [][2]string
	if IsSynthetic(r) {
		rows = append(rows, [2]string{"lens-dump id", r.ID + " — synthesised by lens-dump; the record has no unique id of its own"})
	}
	for _, f := range flat(r.Raw, "", nil) {
		rows = append(rows, [2]string{f.Key, show(f.Val, RefTypes[[2]string{r.Type, f.Key}], records)})
	}
	return rows
}

// Tree is one group of the inventory tree: the keys under it, split further in Sub, or, at the bottom, not.
type Tree struct {
	Name string
	Keys []string
	Sub  []Tree
}

// DeviceGroups nests device keys under hardwareFamily then hardwareModel.
func DeviceGroups(records map[string]*Record, keys []string) []Tree {
	field := func(f, none string) func(string) string {
		return func(k string) string {
			if v, _ := records[k].Raw.Get(f); truthy(v) {
				return pyStr(v)
			}
			return none
		}
	}
	return nest(keys, field("hardwareFamily", NoFamily), field("hardwareModel", NoModel))
}

// PolicyLevels are where a policy is assigned, in the order the tree shows them: by policyDeploymentScope, or for
// a user group's policy (which has none) by its type. A scope not listed shows under its own name.
var PolicyLevels = []struct{ Name, Scopes string }{
	{"TENANT", "GLOBAL DEVICE_MODEL FAMILY_MODEL"},
	{"DEVICE GROUP", "GROUP FAMILY_GROUP"},
	{"SITE", "SITE FAMILY_SITE"},
	{"DEVICE USER GROUP", "user_group"},
	{"INDIVIDUAL DEVICE", "DEVICE"},
}

// text is a field as text, "" when null, missing or empty.
func text(o Obj, f string) string {
	if v, _ := o.Get(f); truthy(v) {
		return pyStr(v)
	}
	return ""
}

// deviceFamily is a device's model's policyFamilyId, the family name policies use; "" if none.
func deviceFamily(d *Record) string {
	if v := policyFamily(d.Raw); truthy(v) {
		return pyStr(v)
	}
	return ""
}

func (g *Graph) policyDevice(p *Record) *Record {
	if id := text(p.Raw, "deviceId"); id != "" {
		return g.Records[Key("Device", id)]
	}
	return nil
}

// PolicyModel is the device model a policy is for: its deviceModel, else its device's model. A user group's
// policy names its model only in its name ("BT700 Device User Group(usr_grp2) Update Policy"): the longest model
// of the tenant (a device's or a policy's) that the name starts with. "" if none.
func (g *Graph) PolicyModel(p *Record) string {
	if m := text(p.Raw, "deviceModel"); m != "" {
		return m
	}
	if d := g.policyDevice(p); d != nil {
		return text(d.Raw, "hardwareModel")
	}
	if text(p.Raw, "type") != "user_group" {
		return ""
	}
	best := ""
	for _, r := range g.Records {
		m := map[string]string{"Device": "hardwareModel", "Policy": "deviceModel"}[r.Type]
		if m = text(r.Raw, m); len(m) > len(best) && strings.HasPrefix(p.Name, m+" ") {
			best = m
		}
	}
	return best
}

// PolicyFamily is the device family a policy is for: its policyFamilyId, else its device's family, else that of
// the tenant's devices of its model. "" if none.
func (g *Graph) PolicyFamily(p *Record) string {
	if f := text(p.Raw, "policyFamilyId"); f != "" {
		return f
	}
	if d := g.policyDevice(p); d != nil && deviceFamily(d) != "" {
		return deviceFamily(d)
	}
	m := g.PolicyModel(p)
	if m == "" {
		return ""
	}
	var devs []string
	for k, r := range g.Records {
		if r.Type == "Device" && text(r.Raw, "hardwareModel") == m && deviceFamily(r) != "" {
			devs = append(devs, k)
		}
	}
	if len(devs) == 0 {
		return ""
	}
	return deviceFamily(g.Records[slices.Min(devs)]) // the same one every run
}

// PolicyGroups nests policy keys under where they are assigned (PolicyLevels), then the device family and model
// they are for (PolicyFamily, PolicyModel).
func PolicyGroups(g *Graph, keys []string) []Tree {
	level := func(k string) string {
		scope := text(g.Records[k].Raw, "policyDeploymentScope")
		if scope == "" {
			scope = text(g.Records[k].Raw, "type")
		}
		for _, l := range PolicyLevels {
			if scope != "" && slices.Contains(strings.Fields(l.Scopes), scope) {
				return l.Name
			}
		}
		if scope == "" {
			return NoScope
		}
		return scope
	}
	family := func(k string) string {
		if f := g.PolicyFamily(g.Records[k]); f != "" {
			return f
		}
		if g.PolicyModel(g.Records[k]) != "" {
			return FamilyUnknown
		}
		return AnyFamily
	}
	model := func(k string) string {
		if m := g.PolicyModel(g.Records[k]); m != "" {
			return m
		}
		return AnyModel
	}
	return nest(keys, level, family, model)
}

// nest groups keys level by level, one label function per level. Names come in PolicyLevels order, then sorted,
// with the "(…)" buckets last; keys keep the order given. Only keys are grouped, so no group is ever empty.
func nest(keys []string, levels ...func(string) string) []Tree {
	if len(levels) == 0 {
		return nil
	}
	by := map[string][]string{}
	var names []string
	for _, k := range keys {
		n := levels[0](k)
		if by[n] == nil {
			names = append(names, n)
		}
		by[n] = append(by[n], k)
	}
	rank := func(n string) int {
		for i, l := range PolicyLevels {
			if l.Name == n {
				return i
			}
		}
		if strings.HasPrefix(n, "(") {
			return len(PolicyLevels) + 1
		}
		return len(PolicyLevels)
	}
	sort.Slice(names, func(i, j int) bool {
		if ri, rj := rank(names[i]), rank(names[j]); ri != rj {
			return ri < rj
		}
		return names[i] < names[j]
	})
	out := make([]Tree, 0, len(names))
	for _, n := range names {
		out = append(out, Tree{n, by[n], nest(by[n], levels[1:]...)})
	}
	return out
}
