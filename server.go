package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
)

//go:embed web/index.html
var indexHTML []byte

type rowJSON struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Synthetic bool   `json:"synthetic"`
}

// groupJSON is one tree group: rows, or (Devices, Policies, and the groups inside them but the last) groups.
type groupJSON struct {
	Header string      `json:"header"`
	Rows   []rowJSON   `json:"rows"`
	Groups []groupJSON `json:"groups"`
}

type entryJSON struct {
	Key       string   `json:"key"`
	Glyph     string   `json:"glyph"`
	Hop       int      `json:"hop"`
	Type      string   `json:"type"`
	Name      string   `json:"name"`
	Synthetic bool     `json:"synthetic"`
	Dangling  bool     `json:"dangling"`
	Routes    []string `json:"routes"`
}

type cascadeJSON struct {
	Header  string      `json:"header"`
	Entries []entryJSON `json:"entries"`
}

// view is the inventory tree for a name filter: types in Plural order, Devices as family → model → device,
// Policies as where assigned → family → model → policy.
func view(g *Graph, filter string) any {
	needle := strings.ToLower(filter)
	incomplete := g.IncompleteTypes()
	rows := func(ks []string) []rowJSON {
		out := []rowJSON{}
		for _, k := range ks {
			r := g.Records[k]
			out = append(out, rowJSON{k, r.Name, IsSynthetic(r)})
		}
		return out
	}
	var sub func([]Tree) []groupJSON
	sub = func(ts []Tree) []groupJSON {
		out := []groupJSON{}
		for _, t := range ts {
			gj := groupJSON{Header: fmt.Sprintf("%s (%d)", t.Name, len(t.Keys))}
			if t.Sub != nil {
				gj.Groups = sub(t.Sub)
			} else {
				gj.Rows = rows(t.Keys)
			}
			out = append(out, gj)
		}
		return out
	}
	groups := []groupJSON{}
	for _, p := range Plural {
		var ks []string
		for _, k := range g.Keys {
			if r := g.Records[k]; r.Type == p[0] && strings.Contains(strings.ToLower(r.Name), needle) {
				ks = append(ks, k)
			}
		}
		sort.SliceStable(ks, func(i, j int) bool {
			a, b := g.Records[ks[i]].Name, g.Records[ks[j]].Name
			return a < b || a == b && ks[i] < ks[j]
		})
		grp := groupJSON{Header: GroupHeader(p[0], len(ks), !incomplete[p[0]])}
		nested := map[string]func(*Graph, []string) []Tree{
			"Device": func(g *Graph, ks []string) []Tree { return DeviceGroups(g.Records, ks) }, "Policy": PolicyGroups}[p[0]]
		if nested != nil {
			grp.Groups = sub(nested(g, ks))
		} else {
			grp.Rows = rows(ks)
		}
		groups = append(groups, grp)
	}
	return map[string]any{"tenantLine": TenantLine(g.Tenant, g.Counts(), incomplete), "legend": Legend, "groups": groups}
}

func cascade(direction string, reached []Reached, incomplete map[string]bool, selectedType string) cascadeJSON {
	c := cascadeJSON{Header: CascadeHeader(direction, reached, incomplete, selectedType), Entries: []entryJSON{}}
	for _, x := range reached {
		e := entryJSON{Key: x.Key, Glyph: CascadeGlyph(direction, x.Hop), Hop: x.Hop, Routes: x.Routes, Name: x.Key, Dangling: x.Record == nil}
		if e.Routes == nil {
			e.Routes = []string{}
		}
		if x.Record != nil {
			e.Type, e.Name, e.Synthetic = x.Record.Type, x.Record.Name, IsSynthetic(x.Record)
		}
		c.Entries = append(c.Entries, e)
	}
	return c
}

// record is everything the page draws for one selection: detail rows, both cascades and the tree marks.
func record(g *Graph, k string) any {
	r := g.Records[k]
	needs, neededBy := g.Needs(k), g.NeededBy(k)
	inc := g.IncompleteTypes()
	return map[string]any{
		"title":     r.Type + "  " + r.Name,
		"detail":    DetailRows(r, g.Records),
		"synthetic": IsSynthetic(r),
		"needs":     cascade("needs", needs, inc, r.Type),
		"usedBy":    cascade("used by", neededBy, inc, r.Type),
		"marks":     MarksFor(k, needs, neededBy),
	}
}

type includedJSON struct {
	Key     string `json:"key"`
	Type    string `json:"type"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Why     string `json:"why"`
	Missing bool   `json:"missing"`
	Implied bool   `json:"implied"`
}

// tickState is the ticks for the page; refused names why a change was refused.
func tickState(t *Ticks, refused error) any {
	st := t.State()
	inc := []includedJSON{}
	for _, x := range st.Included {
		inc = append(inc, includedJSON{x.Key, x.Type, x.ID, x.Name, x.Why, x.Missing, x.Implied})
	}
	return map[string]any{"selected": st.Selected, "included": inc, "mayBeIncomplete": st.MayBeIncomplete,
		"path": st.Path, "blocked": st.Blocked, "saveError": st.SaveError, "error": errText(refused)}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// safeName keeps [A-Za-z0-9._-] of a tenant name for a download file name; anything else becomes "-".
func safeName(s string) string {
	out := []rune{}
	for _, r := range s {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-') {
			out = append(out, r)
		} else {
			out = append(out, '-')
		}
	}
	name := strings.TrimLeft(string(out), ".-")
	if name == "" {
		return "lens-dump"
	}
	return name
}

// sameSiteJSON lets a write through only as a JSON request from the page itself: a cross-origin page cannot
// send application/json without a CORS preflight, which is never answered, and a browser names its Origin.
func sameSiteJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return false
	}
	o := r.Header.Get("Origin")
	return o == "" || o == "http://"+r.Host
}

// NewHandler serves the page and its two JSON endpoints under /<token>/, only to a Host of 127.0.0.1:<port> or
// localhost:<port> (a DNS-rebinding guard: another site's page cannot reach the inventory under its own name).
func NewHandler(g *Graph, ticks *Ticks, token string, port int) http.Handler {
	hosts := map[string]bool{fmt.Sprintf("127.0.0.1:%d", port): true, fmt.Sprintf("localhost:%d", port): true}
	prefix := "/" + token + "/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		path, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		var body any
		status := http.StatusOK
		switch path {
		case "":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy",
				"default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'")
			w.Write(indexHTML)
			return
		case "api/view":
			body = view(g, r.URL.Query().Get("filter"))
		case "api/record":
			k := r.URL.Query().Get("key")
			if g.Records[k] == nil {
				http.NotFound(w, r)
				return
			}
			body = record(g, k)
		case "api/migration":
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			body = tickState(ticks, nil)
		case "api/tick":
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if !sameSiteJSON(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			var req struct {
				Key    string   `json:"key"`
				Keys   []string `json:"keys"` // a group box or "Untick all": one change, one save
				Ticked bool     `json:"ticked"`
			}
			// A group box sends every key under it: about 50 bytes a record.
			if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			// A failed save is reported in the state (saveError) and the tick is kept; a refused change is 409.
			set := func() error { return ticks.Set(req.Key, req.Ticked) }
			if req.Keys != nil {
				set = func() error { return ticks.SetMany(req.Keys, req.Ticked) }
			}
			var refused error
			if err := set(); err != nil && !errors.Is(err, errNotSaved) {
				status, refused = http.StatusConflict, err
			}
			body = tickState(ticks, refused)
		case "api/export":
			name, _ := g.Tenant.Get("name")
			fn := safeName(pyStr(name))
			if name == nil {
				fn = "lens-dump"
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.snapshot.json"`, fn, time.Now().Format("2006-01-02")))
			w.Write(ticks.Export())
			return
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(body)
	})
}
