package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// Included is one record of a migration set: why it is in, whether the data has it, and whether another
// record in the set pulls it in (its box is then ticked and cannot be unticked).
type Included struct {
	Key, Type, ID, Name, Why string
	Missing, Implied         bool
}

// MigrationSet is what migrating selected takes, from the user's point of view: everything a record needs, and
// every policy that applies to it (a device is expected to behave the same afterwards). A policy brings nothing
// itself, or one X52 would pull in its family policy and through it every device of the family. What merely
// uses a record (a site's rooms and devices) never comes along.
func (g *Graph) MigrationSet(selected []string) []Included {
	out, _ := g.closure(selected)
	isSel := map[string]bool{}
	for _, k := range selected {
		isSel[k] = true
	}
	reach := map[string]map[string]bool{} // selected key -> what it alone pulls in
	for k := range isSel {
		_, reach[k] = g.closure([]string{k})
	}
	// A tick is implied only by a tick that it does not itself pull in: in a containment cycle neither side locks
	// the other, so ticking dev-x keeps its own box free and ticking both leaves a way out.
	implied := map[string]bool{}
	for t := range isSel {
		for s := range reach[t] {
			if s != t && isSel[s] && !reach[s][t] {
				implied[s] = true
			}
		}
	}
	for i := range out {
		out[i].Implied = !isSel[out[i].Key] || implied[out[i].Key]
	}
	return out
}

// closure walks breadth-first from start in the given order; first reach names the why.
func (g *Graph) closure(start []string) ([]Included, map[string]bool) {
	var out []Included
	in := map[string]bool{}
	var queue []string
	add := func(k, why string) {
		if in[k] {
			return
		}
		x := Included{Key: k, Name: k, Why: why, Missing: true}
		x.Type, x.ID, _ = strings.Cut(k, ":")
		if r := g.Records[k]; r != nil {
			x.Type, x.ID, x.Name, x.Missing = r.Type, r.ID, r.Name, false
		}
		in[k] = true
		out = append(out, x)
		queue = append(queue, k)
	}
	ticked := map[string]bool{}
	for _, k := range start {
		add(k, "selected")
		ticked[k] = true
	}
	policiesOn := func(k string, fit *Record) {
		for _, e := range g.Rdeps[k] {
			if src := g.Records[e.Src]; src != nil && src.Type == "Policy" && (fit == nil || g.fits(src, fit)) {
				add(e.Src, "applies to "+g.Records[k].Name)
			}
		}
	}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		r := g.Records[k]
		if r == nil || r.Type == "ResourceFile" { // a file brings nothing, least of all the policies using it
			continue
		}
		if r.Type == "Policy" { // a policy brings only the files its settings use, never what it applies to
			for _, e := range g.Deps[k] {
				if dst := g.Records[e.Dst]; dst != nil && dst.Type == "ResourceFile" {
					add(e.Dst, "needed by "+r.Name)
				}
			}
			continue
		}
		for _, e := range g.Deps[k] {
			add(e.Dst, "needed by "+r.Name)
		}
		// A ticked site, device group or user group brings every policy on it; a device brings only those of its
		// site and device groups that fit it, or ticking a TC10 would bring the settings of the Studio X52 in the
		// same room. It never brings a user group: that takes its user, and users are not read.
		if !holdsPolicies[r.Type] || ticked[k] {
			policiesOn(k, nil)
		}
		if r.Type == "Device" {
			seen := map[string]bool{k: true}
			for walk := []string{k}; len(walk) > 0; walk = walk[1:] {
				for _, e := range g.Deps[walk[0]] {
					if dst := g.Records[e.Dst]; dst != nil && !seen[e.Dst] && dst.Type != "Policy" {
						seen[e.Dst] = true
						walk = append(walk, e.Dst)
						if holdsPolicies[dst.Type] {
							policiesOn(e.Dst, r)
						}
					}
				}
			}
		}
	}
	return out, in
}

// holdsPolicies are the types whose policies a device brings only when they fit it.
var holdsPolicies = map[string]bool{"Site": true, "DeviceGroup": true}

// fits: a policy for a model (PolicyModel) or a family (policyFamilyId) applies only to devices of it.
func (g *Graph) fits(policy, device *Record) bool {
	if m := g.PolicyModel(policy); m != "" && m != text(device.Raw, "hardwareModel") {
		return false
	}
	f := text(policy.Raw, "policyFamilyId")
	return f == "" || f == deviceFamily(device)
}

// MigrationMayBeIncomplete: Policies are never proven complete, so an unreturned policy could apply to any
// Device, Site or DeviceGroup in the set.
func (g *Graph) MigrationMayBeIncomplete(set []Included) bool {
	if !g.IncompleteTypes()["Policy"] {
		return false
	}
	for _, x := range set {
		if !x.Missing && (x.Type == "Device" || x.Type == "Site" || x.Type == "DeviceGroup") {
			return true
		}
	}
	return false
}

// TicksDocument is the migration section / migration.json: only "selected" is read back, "included" is
// recomputed from the data each time, so implied ticks always match it.
func (g *Graph) TicksDocument(selected []string) Obj {
	return g.ticksDocument(selected, g.MigrationSet(selected))
}

func (g *Graph) ticksDocument(selected []string, set []Included) Obj {
	id, _ := g.Tenant.Get("id")
	name, _ := g.Tenant.Get("name")
	sel := []any{}
	for _, k := range selected {
		sel = append(sel, k)
	}
	inc := []any{}
	for _, x := range set {
		inc = append(inc, Obj{{"key", x.Key}, {"type", x.Type}, {"id", x.ID}, {"name", x.Name}, {"why", x.Why},
			{"missing", x.Missing}, {"implied", x.Implied}})
	}
	return Obj{{"tenant", Obj{{"id", idText(id)}, {"name", name}}}, {"selected", sel}, {"included", inc},
		{"mayBeIncomplete", g.MigrationMayBeIncomplete(set)}}
}

func notTicks(what string) error { return errors.New("not a lens-dump ticks file: " + what) }

// ParseTicks reads the tenant id and the explicit ticks of a migration section or migration.json.
func ParseTicks(v any) (string, []string, error) {
	o, ok := v.(Obj)
	if !ok {
		return "", nil, notTicks("not an object")
	}
	tv, _ := o.Get("tenant")
	to, _ := tv.(Obj)
	idv, _ := to.Get("id")
	id, ok := idv.(string)
	if !ok {
		return "", nil, notTicks("tenant.id is not a string")
	}
	sv, ok := o.Get("selected")
	l, isList := sv.([]any)
	if !ok || !isList {
		return "", nil, notTicks("selected is not a list")
	}
	sel := []string{}
	for _, x := range l {
		k, ok := x.(string)
		if !ok {
			return "", nil, notTicks("selected holds a non-string")
		}
		if strings.HasPrefix(k, "User:") { // ticked in a version that read users (up to v1.2.0)
			continue
		}
		if !slices.Contains(sel, k) { // a hand-edited file may list one twice: one click must untick it
			sel = append(sel, k)
		}
	}
	return id, sel, nil
}

// writeAtomic replaces path with data, readable by the owner only, and never leaves a half-written file:
// it writes a temporary file beside it and renames that over the target.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".lens-dump-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(0o600)
	if err != nil && runtime.GOOS == "windows" {
		err = nil // no mode bits: the folder's permissions apply
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync() // on disk before it replaces the old file: it may be the only copy of a fetch
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Ticks holds the explicit ticks and saves them on every change: into the opened snapshot file (inSnapshot)
// or into a separate ticks file.
type Ticks struct {
	mu                 sync.Mutex
	g                  *Graph
	snap               *Snapshot
	path               string
	inSnapshot         bool
	selected           []string
	blocked, saveError string
	// What the file held when it was last read or written: a save never overwrites anything else.
	onDisk       []byte
	onDiskExists bool
	// The migration set of setFor: worked out again only when the ticks change.
	set    []Included
	setFor []string
}

// migration is the migration set of the ticks; the caller holds mu.
func (t *Ticks) migration() []Included {
	if t.set == nil || !slices.Equal(t.setFor, t.selected) {
		t.set, t.setFor = t.g.MigrationSet(t.selected), slices.Clone(t.selected)
	}
	return t.set
}

type TickState struct {
	Selected                 []string
	Included                 []Included
	MayBeIncomplete          bool
	Path, Blocked, SaveError string
}

// tenantLabel names a tenant for a message: "Name (id)", or the id alone.
func tenantLabel(id string, name any) string {
	if n, ok := name.(string); ok && n != "" {
		return n + " (" + id + ")"
	}
	return id
}

// OpenTicks reads the ticks from path. A file that cannot be read or belongs to another tenant is neither
// loaded nor overwritten (blocked): the page says why, and browsing goes on.
func OpenTicks(g *Graph, snap *Snapshot, path string, inSnapshot bool) *Ticks {
	t := &Ticks{g: g, snap: snap, path: path, inSnapshot: inSnapshot, selected: []string{}}
	block := func(why string) *Ticks {
		t.blocked = why + "; ticks are not saved (use --migration to pick another file)"
		return t
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return block(err.Error())
	}
	t.onDisk, t.onDiskExists = data, err == nil
	var v any
	if inSnapshot {
		if snap.Migration == nil {
			return t
		}
		v = snap.Migration
	} else {
		if !t.onDiskExists {
			return t
		}
		if v, err = Decode(data); err != nil {
			return block(path + ": " + notTicks(err.Error()).Error())
		}
	}
	id, sel, err := ParseTicks(v)
	if err != nil {
		return block(path + ": " + err.Error())
	}
	if own, _ := g.Tenant.Get("id"); id != idText(own) {
		// A list for one tenant must never be applied to, or replaced by, another.
		to, _ := v.(Obj).Get("tenant")
		tobj, _ := to.(Obj)
		name, _ := tobj.Get("name")
		ownName, _ := g.Tenant.Get("name")
		return block(fmt.Sprintf("%s belongs to tenant %s, not %s", path, tenantLabel(id, name), tenantLabel(idText(own), ownName)))
	}
	t.selected = sel
	return t
}

// Adopt takes over old's ticks and saves them here: --save-snapshot moves the ticks into the new file.
func (t *Ticks) Adopt(old *Ticks) {
	old.mu.Lock()
	sel := append([]string{}, old.selected...)
	old.mu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blocked != "" || len(sel) == 0 || slices.Equal(sel, t.selected) {
		return
	}
	t.selected = sel
	t.saved(t.save())
}

// errNotSaved marks a Set error as a failed save (the tick is kept), not a refused change.
var errNotSaved = errors.New("ticks not saved")

func (t *Ticks) saved(err error) error {
	t.saveError = ""
	if err != nil {
		t.saveError = "ticks not saved: " + err.Error()
		return fmt.Errorf("%w: %v", errNotSaved, err)
	}
	return nil
}

// Set ticks or unticks key and saves. A save error is returned and shown, and the change is kept in memory.
func (t *Ticks) Set(key string, on bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blocked != "" {
		return errors.New(t.blocked)
	}
	i := slices.Index(t.selected, key)
	switch {
	case on && i >= 0:
		return nil
	case on && t.g.Records[key] == nil:
		return fmt.Errorf("%s is not in the data", key)
	case on && IsSynthetic(t.g.Records[key]):
		// Its key is made up from where it sits in the data: a later snapshot may give it to another record.
		return fmt.Errorf("%s has no id of its own and cannot be ticked", key)
	case on:
		t.selected = append(t.selected, key)
	case i < 0:
		return fmt.Errorf("%s is not ticked", key)
	default:
		for _, x := range t.migration() {
			if x.Key == key && x.Implied {
				return fmt.Errorf("%s is pulled in by another ticked record and stays in", key)
			}
		}
		t.selected = slices.Delete(t.selected, i, i+1)
	}
	return t.saved(t.save())
}

// SetMany ticks or unticks several keys as one change and one save: a group box, or "Untick all". Ticking is
// refused as a whole if any key cannot be ticked. Unticking takes every given key out of the explicit ticks,
// even one another tick pulls in (it stays in the set, pulled in); keys not ticked are ignored.
func (t *Ticks) SetMany(keys []string, on bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blocked != "" {
		return errors.New(t.blocked)
	}
	sel := slices.Clone(t.selected)
	for _, k := range keys {
		i := slices.Index(sel, k)
		switch {
		case on && i >= 0:
		case on && t.g.Records[k] == nil:
			return fmt.Errorf("%s is not in the data", k)
		case on && IsSynthetic(t.g.Records[k]):
			return fmt.Errorf("%s has no id of its own and cannot be ticked", k)
		case on:
			sel = append(sel, k)
		case i >= 0:
			sel = slices.Delete(sel, i, i+1)
		}
	}
	if slices.Equal(sel, t.selected) {
		return nil
	}
	t.selected = sel
	return t.saved(t.save())
}

// save writes the ticks file, unless it changed on disk since this process last read or wrote it (a second
// window on the same file, or a snapshot refreshed by another run) or the file is marked read-only.
func (t *Ticks) save() error {
	cur, err := os.ReadFile(t.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if exists := err == nil; exists != t.onDiskExists || !bytes.Equal(cur, t.onDisk) {
		return fmt.Errorf("%s changed on disk since it was opened; not overwritten (use Export to keep your ticks)", t.path)
	}
	if st, err := os.Stat(t.path); err == nil && runtime.GOOS != "windows" && st.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("%s is read-only", t.path) // Windows refuses the rename itself
	}
	data := t.fileBytes()
	if err := writeAtomic(t.path, data); err != nil {
		return err
	}
	t.onDisk, t.onDiskExists = data, true
	return nil
}

// fileBytes is what the ticks file holds now; the caller holds mu.
func (t *Ticks) fileBytes() []byte {
	if !t.inSnapshot {
		return EncodePython(t.g.ticksDocument(t.selected, t.migration()))
	}
	return t.snapshotBytes()
}

func (t *Ticks) snapshotBytes() []byte {
	s := *t.snap
	s.Migration = nil // a snapshot with nothing ticked stays byte-identical to the Python version's
	if len(t.selected) > 0 {
		s.Migration = t.g.ticksDocument(t.selected, t.migration())
	}
	return s.JSON()
}

// Export is the data with the current ticks, as one snapshot file.
func (t *Ticks) Export() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotBytes()
}

func (t *Ticks) State() TickState {
	t.mu.Lock()
	defer t.mu.Unlock()
	set := t.migration()
	return TickState{append([]string{}, t.selected...), set, t.g.MigrationMayBeIncomplete(set), t.path, t.blocked, t.saveError}
}
