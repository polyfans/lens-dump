package main

import (
	"fmt"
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

const NoFamily, NoModel = "(no family)", "(no model)"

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
	v, _ := r.Raw.Get(f)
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

type ModelGroup struct {
	Model string
	Keys  []string
}

type FamilyGroup struct {
	Family string
	Count  int
	Models []ModelGroup
}

// DeviceGroups nests device keys under hardwareFamily then hardwareModel: names sorted, the unknown bucket last
// at each level, keys kept in the order given. Only keys are grouped, so a filtered-out family vanishes.
func DeviceGroups(records map[string]*Record, keys []string) []FamilyGroup {
	tree := map[string]map[string][]string{}
	name := func(r *Record, field, none string) string {
		if v, _ := r.Raw.Get(field); truthy(v) {
			return pyStr(v)
		}
		return none
	}
	for _, k := range keys {
		f, m := name(records[k], "hardwareFamily", NoFamily), name(records[k], "hardwareModel", NoModel)
		if tree[f] == nil {
			tree[f] = map[string][]string{}
		}
		tree[f][m] = append(tree[f][m], k)
	}
	sorted := func(names []string, none string) []string {
		sort.Slice(names, func(i, j int) bool {
			if (names[i] == none) != (names[j] == none) {
				return names[j] == none
			}
			return names[i] < names[j]
		})
		return names
	}
	var out []FamilyGroup
	var fams []string
	for f := range tree {
		fams = append(fams, f)
	}
	for _, f := range sorted(fams, NoFamily) {
		var models []string
		for m := range tree[f] {
			models = append(models, m)
		}
		fg := FamilyGroup{Family: f}
		for _, m := range sorted(models, NoModel) {
			fg.Models = append(fg.Models, ModelGroup{m, tree[f][m]})
			fg.Count += len(tree[f][m])
		}
		out = append(out, fg)
	}
	return out
}
