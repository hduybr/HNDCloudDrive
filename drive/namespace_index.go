package drive

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// NamespaceIndex is the reusable remote namespace catalog. It indexes
// metadata independently of hydration limits and local/remote write policy.
// A lost-access or removed object becomes a retained departure record;
// neither this index nor its delta planner deletes local payloads.
type NamespaceNode struct {
	File      File
	Parent    string
	LocalName string
}
type NamespaceIndex struct {
	RootID, Cursor string
	Nodes          map[string]NamespaceNode
	Departed       map[string]NamespaceNode
}
type NamespaceSource interface {
	StartToken(context.Context) (string, error)
	NamespaceChildren(context.Context, string, string) ([]NamespaceNode, string, error)
	NamespaceChanges(context.Context, string) (NamespacePage, error)
}
type NamespaceEvent struct {
	ID      string
	Removed bool
	Node    *NamespaceNode
}
type NamespacePage struct {
	Events      []NamespaceEvent
	Next, Start string
}
type NamespaceDelta struct {
	ID                                                          string
	Before, After                                               *NamespaceNode
	Added, Departed, Relocated, ContentChanged, MetadataChanged bool
}
type NamespaceLimits struct{ Nodes, Depth, Pages, Events int }

func DefaultNamespaceLimits() NamespaceLimits {
	return NamespaceLimits{Nodes: 100000, Depth: 128, Pages: 4096, Events: 100000}
}
func (l NamespaceLimits) valid() bool {
	return l.Nodes > 0 && l.Depth > 0 && l.Pages > 0 && l.Events > 0
}
func validNamespaceNode(n NamespaceNode) bool {
	v, e := strconv.ParseUint(n.File.Version, 10, 64)
	return validID(n.File.ID) && validID(n.Parent) && n.File.ID != n.Parent && e == nil && v > 0 && !n.File.Trashed && n.File.MimeType != "" && n.File.Name != ""
}
func foldNamespace(s string) string {
	// Unicode simple-fold classes are conservative collision keys. The
	// concrete Windows adapter must additionally reject existing path aliases.
	return strings.Map(func(r rune) rune {
		min := r
		for q := unicode.SimpleFold(r); q != r; q = unicode.SimpleFold(q) {
			if q < min {
				min = q
			}
		}
		return min
	}, s)
}
func assignNamespaceNames(nodes, old map[string]NamespaceNode) error {
	counts := map[string]int{}
	for _, n := range nodes {
		counts[n.Parent+"\x00"+foldNamespace(n.File.Name)]++
	}
	used := map[string]bool{}
	for id, n := range nodes {
		name := n.File.Name
		prior, existed := old[id]
		if !portableName(name) || counts[n.Parent+"\x00"+foldNamespace(name)] > 1 ||
			(existed && prior.File.Name == n.File.Name && prior.LocalName == fallbackName(id)) {
			name = fallbackName(id)
		}
		k := n.Parent + "\x00" + foldNamespace(name)
		if used[k] {
			return errors.New("ambiguous namespace projection")
		}
		used[k] = true
		n.LocalName = name
		nodes[id] = n
	}
	return nil
}
func (s NamespaceIndex) Validate(l NamespaceLimits) error {
	if !l.valid() || !validID(s.RootID) || s.Cursor == "" || len(s.Cursor) > 8192 || s.Nodes == nil || s.Departed == nil || len(s.Nodes) > l.Nodes || len(s.Departed) > l.Nodes {
		return errors.New("invalid namespace catalog")
	}
	used := make(map[string]bool, len(s.Nodes))
	for id, n := range s.Nodes {
		if id == s.RootID || id != n.File.ID || !validNamespaceNode(n) || ((n.LocalName != n.File.Name || !portableName(n.LocalName)) && n.LocalName != fallbackName(id)) {
			return errors.New("invalid namespace member")
		}
		k := n.Parent + "\x00" + foldNamespace(n.LocalName)
		if used[k] {
			return errors.New("duplicate projected name")
		}
		used[k] = true
		if _, ok := s.Departed[id]; ok {
			return errors.New("live and departed identities overlap")
		}
	}
	for id, n := range s.Departed {
		if id == s.RootID || id != n.File.ID || !validNamespaceNode(n) || ((n.LocalName != n.File.Name || !portableName(n.LocalName)) && n.LocalName != fallbackName(id)) {
			return errors.New("invalid departure record")
		}
	}
	// Each node has one parent. Memoize depths instead of constructing
	// another catalog, child lists and a second set of file metadata.
	depth := make(map[string]int, len(s.Nodes))
	var chain []string
	for id := range s.Nodes {
		chain = chain[:0]
		d := 0
		for cur := id; cur != s.RootID; {
			if known, ok := depth[cur]; ok {
				if known < 0 {
					return errors.New("namespace cycle")
				}
				d = known
				break
			}
			if len(chain) >= l.Depth {
				return errors.New("namespace traversal budget exceeded")
			}
			n, ok := s.Nodes[cur]
			if !ok {
				return errors.New("catalog contains unreachable nodes")
			}
			depth[cur] = -1
			chain = append(chain, cur)
			if n.Parent != s.RootID {
				parent, ok := s.Nodes[n.Parent]
				if !ok || parent.File.MimeType != FolderMime {
					return errors.New("invalid namespace parent")
				}
			}
			cur = n.Parent
		}
		if d > l.Depth-len(chain) {
			return errors.New("namespace traversal budget exceeded")
		}
		for i := len(chain) - 1; i >= 0; i-- {
			d++
			depth[chain[i]] = d
		}
	}
	return nil
}
func reachableNamespace(root string, nodes map[string]NamespaceNode, l NamespaceLimits) (map[string]NamespaceNode, error) {
	children := map[string][]string{}
	for id, n := range nodes {
		if id != n.File.ID || !validNamespaceNode(n) || id == root {
			return nil, errors.New("invalid namespace topology")
		}
		children[n.Parent] = append(children[n.Parent], id)
	}
	out := map[string]NamespaceNode{}
	type item struct {
		id    string
		depth int
	}
	stack := []item{{root, 0}}
	for len(stack) > 0 {
		last := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, id := range children[last.id] {
			if last.depth >= l.Depth || len(out) >= l.Nodes {
				return nil, errors.New("namespace traversal budget exceeded")
			}
			if _, ok := out[id]; ok {
				return nil, errors.New("namespace cycle")
			}
			n := nodes[id]
			out[id] = n
			if n.File.MimeType == FolderMime {
				stack = append(stack, item{id, last.depth + 1})
			} else if len(children[id]) != 0 {
				return nil, errors.New("non-folder has children")
			}
		}
	}
	return out, nil
}
func copyNodes(m map[string]NamespaceNode) map[string]NamespaceNode {
	n := make(map[string]NamespaceNode, len(m))
	for k, v := range m {
		n[k] = v
	}
	return n
}
func sameContent(a, b File) bool {
	if a.MimeType != b.MimeType || a.SHA256 != b.SHA256 || a.MD5 != b.MD5 || a.Revision != b.Revision {
		return false
	}
	if a.Size == nil || b.Size == nil {
		return a.Size == nil && b.Size == nil
	}
	return *a.Size == *b.Size
}
func newerNamespace(a, b NamespaceNode) (NamespaceNode, error) {
	// Never regress a version after a list races with the change feed.
	av, _ := strconv.ParseUint(a.File.Version, 10, 64)
	bv, _ := strconv.ParseUint(b.File.Version, 10, 64)
	if bv > av {
		return b, nil
	}
	if bv < av {
		return a, nil
	}
	if a.Parent != b.Parent || a.File.Name != b.File.Name || !sameContent(a.File, b.File) {
		return NamespaceNode{}, errors.New("ambiguous same-version namespace metadata")
	}
	return b, nil
}

type namespaceScanner struct {
	source      NamespaceSource
	limits      NamespaceLimits
	pages, seen int
}

func (s *namespaceScanner) children(ctx context.Context, id string) ([]NamespaceNode, error) {
	var out []NamespaceNode
	page := ""
	tokens := map[string]bool{}
	ids := map[string]bool{}
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if s.pages >= s.limits.Pages || tokens[page] {
			return nil, errors.New("namespace page budget/cycle")
		}
		s.pages++
		tokens[page] = true
		list, next, e := s.source.NamespaceChildren(ctx, id, page)
		if e != nil {
			return nil, e
		}
		for _, n := range list {
			if !validNamespaceNode(n) || n.Parent != id || ids[n.File.ID] {
				return nil, errors.New("inconsistent namespace listing")
			}
			ids[n.File.ID] = true
			out = append(out, n)
			s.seen++
			if s.seen > s.limits.Nodes {
				return nil, errors.New("namespace listing budget exceeded")
			}
		}
		if next == "" {
			return out, nil
		}
		if len(next) > 8192 {
			return nil, errors.New("invalid namespace page token")
		}
		page = next
	}
}
func (s *namespaceScanner) subtree(ctx context.Context, root string) (map[string]NamespaceNode, error) {
	type item struct {
		id    string
		depth int
	}
	out := map[string]NamespaceNode{}
	stack := []item{{root, 0}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.depth > s.limits.Depth {
			return nil, errors.New("namespace depth budget exceeded")
		}
		children, e := s.children(ctx, it.id)
		if e != nil {
			return nil, e
		}
		for _, n := range children {
			if n.File.ID == root {
				return nil, errors.New("namespace folder cycle")
			}
			if _, ok := out[n.File.ID]; ok {
				return nil, errors.New("duplicate namespace ID")
			}
			out[n.File.ID] = n
			if n.File.MimeType == FolderMime {
				stack = append(stack, item{n.File.ID, it.depth + 1})
			}
		}
	}
	return out, nil
}

// Bootstrap captures the change token before listing. Any changes concurrent
// with the initial scan are reconciled by the first incremental Poll.
func BootstrapNamespace(ctx context.Context, source NamespaceSource, root string, l NamespaceLimits) (NamespaceIndex, error) {
	if source == nil || !validID(root) || !l.valid() {
		return NamespaceIndex{}, errors.New("invalid namespace bootstrap")
	}
	token, e := source.StartToken(ctx)
	if e != nil {
		return NamespaceIndex{}, e
	}
	scan := namespaceScanner{source: source, limits: l}
	nodes, e := scan.subtree(ctx, root)
	if e != nil {
		return NamespaceIndex{}, e
	}
	if e = assignNamespaceNames(nodes, nil); e != nil {
		return NamespaceIndex{}, e
	}
	result := NamespaceIndex{RootID: root, Cursor: token, Nodes: nodes, Departed: map[string]NamespaceNode{}}
	if e = result.Validate(l); e != nil {
		return NamespaceIndex{}, e
	}
	return result, nil
}

// PollNamespace reads a complete bounded change batch, and refreshes only
// newly arrived folder subtrees (which may contain unchanged descendants).
// It returns a NEW index and delta; the caller must persist the new index
// atomically before publishing its cursor. The old index is never mutated.
func PollNamespace(ctx context.Context, source NamespaceSource, old NamespaceIndex, l NamespaceLimits) (NamespaceIndex, []NamespaceDelta, error) {
	if source == nil {
		return NamespaceIndex{}, nil, errors.New("namespace source required")
	}
	if e := old.Validate(l); e != nil {
		return NamespaceIndex{}, nil, e
	}
	// Defer cloning large catalogs until a validated feed event can mutate them.
	// Most Drive polls have no events, so preserve the old checked topology.
	var candidates, departed map[string]NamespaceNode
	token := old.Cursor
	tokens := map[string]bool{}
	events := 0
	removed := map[string]bool{}
	for pages := 0; ; pages++ {
		if e := ctx.Err(); e != nil {
			return NamespaceIndex{}, nil, e
		}
		if pages >= l.Pages || tokens[token] {
			return NamespaceIndex{}, nil, errors.New("namespace feed budget/cycle")
		}
		tokens[token] = true
		page, e := source.NamespaceChanges(ctx, token)
		if e != nil {
			return NamespaceIndex{}, nil, e
		}
		if (page.Next == "") == (page.Start == "") {
			return NamespaceIndex{}, nil, errors.New("invalid namespace continuation")
		}
		if len(page.Events) > 0 && candidates == nil {
			candidates = copyNodes(old.Nodes)
			departed = copyNodes(old.Departed)
		}
		for _, v := range page.Events {
			events++
			if events > l.Events || !validID(v.ID) {
				return NamespaceIndex{}, nil, errors.New("namespace event budget/identity")
			}
			if v.ID == old.RootID {
				if v.Removed || v.Node == nil || v.Node.File.Trashed || v.Node.File.MimeType != FolderMime {
					return NamespaceIndex{}, nil, errors.New("namespace root unavailable")
				}
				continue
			}
			if v.Removed || (v.Node != nil && v.Node.File.Trashed) {
				delete(candidates, v.ID)
				removed[v.ID] = true
				continue
			}
			if v.Node == nil || v.Node.File.ID != v.ID {
				return NamespaceIndex{}, nil, errors.New("invalid namespace change")
			}
			if v.Node.Parent == "" {
				// No parent means inaccessible or outside My Drive; never interpret
				// it as authorization to delete a local file.
				delete(candidates, v.ID)
				removed[v.ID] = true
				continue
			}
			if !validNamespaceNode(*v.Node) {
				return NamespaceIndex{}, nil, errors.New("invalid namespace node in feed")
			}
			next := *v.Node
			if prev, ok := candidates[v.ID]; ok {
				next, e = newerNamespace(prev, next)
				if e != nil {
					return NamespaceIndex{}, nil, e
				}
			}
			candidates[v.ID] = next
			delete(removed, v.ID)
		}
		if page.Next == "" {
			token = page.Start
			break
		}
		if len(page.Next) > 8192 {
			return NamespaceIndex{}, nil, errors.New("invalid next page token")
		}
		token = page.Next
	}
	if events == 0 {
		// old.Validate already verified topology, names and departure records.
		// A complete event-free feed cannot change membership or content.
		// Advance only the bounded Google cursor while returning independent
		// map copies: callers may save the new checkpoint without aliasing old.
		if len(token) == 0 || len(token) > 8192 {
			return NamespaceIndex{}, nil, errors.New("invalid namespace start token")
		}
		return NamespaceIndex{RootID: old.RootID, Cursor: token,
			Nodes: copyNodes(old.Nodes), Departed: copyNodes(old.Departed)}, nil, nil
	}
	// Account feed contains unrelated entries. Keep them transient only.
	// A newly entered folder requires a subtree scan to discover children
	// with no individual change event. Existing-folder renames do not.
	scan := namespaceScanner{source: source, limits: l}
	scanned := map[string]bool{}
	for {
		reachable, e := reachableNamespace(old.RootID, candidates, l)
		if e != nil {
			return NamespaceIndex{}, nil, e
		}
		var fresh []string
		for id, n := range reachable {
			if n.File.MimeType == FolderMime && !scanned[id] {
				if before, ok := old.Nodes[id]; !ok || before.File.MimeType != FolderMime {
					fresh = append(fresh, id)
				}
			}
		}
		if len(fresh) == 0 {
			candidates = reachable
			break
		}
		// Scan only topmost new folders, not every nested new child.
		sort.Strings(fresh)
		for _, id := range fresh {
			if scanned[id] {
				continue
			}
			n := reachable[id]
			covered := false
			for parent := n.Parent; parent != old.RootID; {
				q, ok := reachable[parent]
				if !ok {
					break
				}
				if _, was := old.Nodes[parent]; !was && !scanned[parent] {
					covered = true
					break
				}
				parent = q.Parent
			}
			if covered {
				continue
			}
			sub, e := scan.subtree(ctx, id)
			if e != nil {
				return NamespaceIndex{}, nil, e
			}
			scanned[id] = true
			for child, next := range sub {
				if prev, ok := candidates[child]; ok {
					next, e = newerNamespace(prev, next)
					if e != nil {
						return NamespaceIndex{}, nil, e
					}
				}
				candidates[child] = next
				if next.File.MimeType == FolderMime {
					scanned[child] = true
				}
				// An object removed in the feed but observed in a newer listing is
				// a race. Retain the prior catalog and retry instead of guessing.
				if removed[child] {
					return NamespaceIndex{}, nil, errors.New("namespace listing raced removal")
				}
			}
		}
	}
	if e := assignNamespaceNames(candidates, old.Nodes); e != nil {
		return NamespaceIndex{}, nil, e
	}
	for id, n := range old.Nodes {
		if _, ok := candidates[id]; !ok {
			departed[id] = n
		}
	}
	for id := range candidates {
		delete(departed, id)
	}
	next := NamespaceIndex{RootID: old.RootID, Cursor: token, Nodes: candidates, Departed: departed}
	if e := next.Validate(l); e != nil {
		return NamespaceIndex{}, nil, e
	}
	return next, DiffNamespace(old, next), nil
}
func DiffNamespace(old, next NamespaceIndex) []NamespaceDelta {
	var out []NamespaceDelta
	for id, a := range old.Nodes {
		b, ok := next.Nodes[id]
		if !ok {
			x := a
			out = append(out, NamespaceDelta{ID: id, Before: &x, Departed: true})
			continue
		}
		relocate := a.Parent != b.Parent || a.LocalName != b.LocalName || a.File.Name != b.File.Name
		content := !sameContent(a.File, b.File)
		meta := a.File.Version != b.File.Version || a.File.Capabilities != b.File.Capabilities
		if relocate || content || meta {
			x, y := a, b
			out = append(out, NamespaceDelta{ID: id, Before: &x, After: &y, Relocated: relocate, ContentChanged: content, MetadataChanged: meta})
		}
	}
	for id, b := range next.Nodes {
		if _, ok := old.Nodes[id]; !ok {
			y := b
			out = append(out, NamespaceDelta{ID: id, After: &y, Added: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RelativePath resolves a projected ID from its parents. An overlong local
// path is reported, never dropped from the metadata catalog.
func (s NamespaceIndex) RelativePath(id string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	units := 0
	for id != s.RootID {
		n, ok := s.Nodes[id]
		if !ok || seen[id] {
			return nil, errors.New("unknown or cyclic projected identity")
		}
		seen[id] = true
		out = append(out, n.LocalName)
		units += len(utf16.Encode([]rune(n.LocalName))) + 1
		if units > 30000 {
			return nil, fmt.Errorf("projected path exceeds Windows namespace limit")
		}
		id = n.Parent
	}
	for a, b := 0, len(out)-1; a < b; a, b = a+1, b-1 {
		out[a], out[b] = out[b], out[a]
	}
	return out, nil
}
