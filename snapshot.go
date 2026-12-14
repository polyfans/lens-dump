package main

import (
	"fmt"
	"slices"
	"strings"
)

// ApiError is a stage-named, redacted failure of the fetch or of reading a snapshot.
type ApiError struct{ Msg string }

func (e *ApiError) Error() string { return e.Msg }

var Stages = []string{"sites", "rooms", "tags", "devices", "policies", "device_groups", "user_groups", "resource_files"}

// Snapshot is raw API data: Tables[stage] is the decoded value as fetched or loaded, unvalidated.
type Snapshot struct {
	Tenant   Obj
	Tables   map[string]any
	Complete Obj
	// Migration is the optional ticks section, last in the file; nil when nothing is ticked. Read as it is:
	// a damaged section blocks the ticks (OpenTicks), not the browsing.
	Migration any
}

func notSnapshot(format string, a ...any) error {
	return &ApiError{"not a lens-dump snapshot: " + fmt.Sprintf(format, a...)}
}

func LoadSnapshot(data []byte) (*Snapshot, error) {
	v, err := Decode(data)
	if err != nil {
		return nil, notSnapshot("%v", err)
	}
	top, ok := v.(Obj)
	if !ok {
		return nil, notSnapshot("top level is not an object")
	}
	s := &Snapshot{Tables: map[string]any{}}
	want := append(append([]string{"tenant"}, Stages...), "complete")
	seen := map[string]bool{}
	for _, f := range top {
		switch {
		case seen[f.Key]:
			return nil, notSnapshot("duplicate key '%s'", f.Key)
		case f.Key == "tenant" || f.Key == "complete":
			o, ok := f.Val.(Obj)
			if !ok {
				return nil, notSnapshot("'%s' is not an object", f.Key)
			}
			if f.Key == "tenant" {
				s.Tenant = o
			} else {
				s.Complete = o
			}
		case f.Key == "migration":
			s.Migration = f.Val
		case f.Key == "users": // saved by a version that read users: see dropUsers
		case slices.Contains(Stages, f.Key):
			s.Tables[f.Key] = f.Val
		default:
			return nil, notSnapshot("unexpected key '%s'", f.Key)
		}
		seen[f.Key] = true
	}
	if !seen["resource_files"] && seen["complete"] {
		// Saved before resource files were fetched: none read, so unknown rather than none.
		seen["resource_files"] = true
		s.Tables["resource_files"] = []any{}
		if _, ok := s.Complete.Get("resource_files"); !ok {
			s.Complete = append(append(Obj{}, s.Complete...), Field{"resource_files", false})
		}
	}
	s.dropUsers()
	// Saved by the build that kept every policy setting value: drop them, as a fetch does now.
	pl, _ := s.Tables["policies"].([]any)
	fl, _ := s.Tables["resource_files"].([]any)
	scrubSettings(pl, fl)
	for _, k := range want {
		if !seen[k] {
			return nil, notSnapshot("missing key '%s'", k)
		}
	}
	return s, nil
}

// dropUsers takes out what versions up to v1.2.0 read about users, so it goes no further than the old file: the
// user of a device, who uploaded a file, how many users there are, and users in the ticks section. That section's
// "included" names them in its reasons too, so it goes as a whole: it is worked out again when the ticks are saved.
func (s *Snapshot) dropUsers() {
	without := func(o Obj, key string) Obj {
		return slices.DeleteFunc(slices.Clone(o), func(f Field) bool { return f.Key == key })
	}
	s.Tenant, s.Complete = without(s.Tenant, "memberCount"), without(s.Complete, "users")
	for table, key := range map[string]string{"devices": "user", "resource_files": "uploadedBy"} {
		rows, _ := s.Tables[table].([]any)
		for i, r := range rows {
			if o, ok := r.(Obj); ok {
				rows[i] = without(o, key)
			}
		}
	}
	mig, _ := s.Migration.(Obj)
	isUser := func(v any) bool {
		if o, ok := v.(Obj); ok {
			v, _ = o.Get("key")
		}
		k, _ := v.(string)
		return strings.HasPrefix(k, "User:")
	}
	sel, _ := mig.Get("selected")
	inc, _ := mig.Get("included")
	sl, _ := sel.([]any)
	il, _ := inc.([]any)
	if !slices.ContainsFunc(sl, isUser) && !slices.ContainsFunc(il, isUser) {
		return
	}
	mig = without(mig, "included")
	for i := range mig {
		if mig[i].Key == "selected" && sl != nil {
			mig[i].Val = slices.DeleteFunc(slices.Clone(sl), isUser)
		}
	}
	s.Migration = mig
}

// JSON is the snapshot file's bytes.
func (s *Snapshot) JSON() []byte {
	o := Obj{{"tenant", s.Tenant}}
	for _, st := range Stages {
		o = append(o, Field{st, s.Tables[st]})
	}
	o = append(o, Field{"complete", s.Complete})
	if s.Migration != nil {
		o = append(o, Field{"migration", s.Migration})
	}
	return EncodePython(o)
}
