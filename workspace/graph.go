// Package workspace defines the fail-closed planning rules for a versioned
// two-way workspace. Provider objects are append-only; this package never
// resolves concurrent edits by timestamp or silently deletes a version.
package workspace

import (
	"errors"
	"regexp"
	"sort"
)

const MaxRevisions = 4096

var (
	ErrIncomplete   = errors.New("version listing incomplete; retry without writes")
	ErrCapacity     = errors.New("workspace version limit reached; no new version was written")
	ErrInvalidGraph = errors.New("version listing has inconsistent identity or ancestry")
	invalidInput    = errors.New("invalid workspace sync observation")
	identifier      = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
	digest          = regexp.MustCompile("^[0-9a-f]{64}$")
)

type Scope struct{ Workspace, Document string }

type Content struct {
	SHA256 string
	Size   int64
}

func (c Content) valid() bool { return c.Size >= 0 && digest.MatchString(c.SHA256) }

type Revision struct {
	Scope    Scope
	ID       string // stable logical operation ID; never reused for another revision
	ObjectID string // immutable provider object ID
	Parent   string // previous operation ID, not an object ID
	Content  Content
}

type Catalog struct {
	scope Scope
	nodes map[string]Revision
	heads []Revision
}

// NewCatalog accepts an explicitly complete, bounded folder listing.
// A missing ancestor or remembered revision may be eventual consistency;
// never select a head and overwrite a working file in that condition.
func NewCatalog(scope Scope, complete bool, records []Revision) (Catalog, error) {
	var out Catalog
	if !complete {
		return out, ErrIncomplete
	}
	if !identifier.MatchString(scope.Workspace) || !identifier.MatchString(scope.Document) || len(records) > MaxRevisions {
		return out, ErrInvalidGraph
	}
	nodes := make(map[string]Revision, len(records))
	objects := make(map[string]string, len(records))
	for _, r := range records {
		if r.Scope != scope || !identifier.MatchString(r.ID) || !identifier.MatchString(r.ObjectID) || !r.Content.valid() || (r.Parent != "" && !identifier.MatchString(r.Parent)) || r.Parent == r.ID {
			return out, ErrInvalidGraph
		}
		if before, exists := nodes[r.ID]; exists && before != r {
			return out, ErrInvalidGraph
		}
		if prior, exists := objects[r.ObjectID]; exists && prior != r.ID {
			return out, ErrInvalidGraph
		}
		nodes[r.ID] = r
		objects[r.ObjectID] = r.ID
	}
	children := map[string][]string{}
	var work []string
	for id, r := range nodes {
		if r.Parent == "" {
			work = append(work, id)
			continue
		}
		if _, exists := nodes[r.Parent]; !exists {
			return out, ErrIncomplete
		}
		children[r.Parent] = append(children[r.Parent], id)
	}
	// Every node must be reachable from a root. With one parent per revision,
	// an unreachable component is a cycle, not a candidate newer version.
	seen := 0
	var heads []Revision
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		seen++
		if len(children[id]) == 0 {
			heads = append(heads, nodes[id])
		}
		work = append(work, children[id]...)
	}
	if seen != len(nodes) {
		return out, ErrInvalidGraph
	}
	sort.Slice(heads, func(i, j int) bool { return heads[i].ID < heads[j].ID })
	return Catalog{scope, nodes, heads}, nil
}

type Action uint8

const (
	NoChange    Action = iota
	Publish            // append a child of Parent; no existing provider object may be updated
	Pull               // apply a verified Head only if Expected still matches; preserve displaced bytes
	Conflict           // never destroy either branch or choose one silently
	HoldMissing        // user might have deleted locally: do not propagate or silently restore
)

// Local is the last verified applied revision and fresh observation of the
// actual working file. Pending means at least one durable local upload awaits
// acknowledgement; a pull must not overtake it.
type Local struct {
	Applied string
	Present bool
	Content Content
	Pending bool
}

type Decision struct {
	Action          Action
	Parent          string
	Head            Revision
	Heads           []Revision
	Expected        Content // fingerprint to recheck at the filesystem boundary
	ExpectedApplied string  // exact local receipt for a Pull, empty only when seeding
	RequireAbsent   bool
}

func (g Catalog) Plan(l Local) (Decision, error) {
	if g.nodes == nil || (l.Present && !l.Content.valid()) || (!l.Present && l.Content != (Content{})) {
		return Decision{}, invalidInput
	}
	var baseline Revision
	if l.Applied != "" {
		var ok bool
		baseline, ok = g.nodes[l.Applied]
		if !ok {
			return Decision{}, ErrIncomplete
		}
	}
	// Don't infer an intentional cloud delete from a missing local working copy.
	if !l.Present && l.Applied != "" {
		return Decision{Action: HoldMissing}, nil
	}
	if l.Pending {
		if len(g.heads) > 1 {
			return Decision{Action: Conflict, Heads: append([]Revision(nil), g.heads...)}, nil
		}
		return Decision{Action: NoChange}, nil
	}
	if l.Present && l.Applied != "" && l.Content != baseline.Content {
		// A local edit causally follows what was on this peer, not the latest
		// remote head. Divergence is explicitly retained even under list delay.
		if len(g.nodes) >= MaxRevisions {
			return Decision{}, ErrCapacity
		}
		return Decision{Action: Publish, Parent: baseline.ID, Expected: l.Content}, nil
	}
	if len(g.heads) > 1 {
		return Decision{Action: Conflict, Heads: append([]Revision(nil), g.heads...)}, nil
	}
	if len(g.heads) == 0 {
		if l.Present {
			return Decision{Action: Publish, Expected: l.Content}, nil
		}
		return Decision{Action: NoChange}, nil
	}
	h := g.heads[0]
	if l.Present && l.Applied == "" {
		// Never silently enroll/overwrite a preexisting working file, even when
		// it happens to have the same bytes as an independently published root.
		return Decision{Action: Conflict, Heads: []Revision{h}}, nil
	}
	if h.ID == l.Applied {
		return Decision{Action: NoChange}, nil
	}
	return Decision{Action: Pull, Head: h, Expected: l.Content, ExpectedApplied: l.Applied, RequireAbsent: !l.Present}, nil
}
