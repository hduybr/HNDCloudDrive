package workspaceproduct

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hnd/clouddrive/journal"
	"hnd/clouddrive/workspace"
)

type fixtureRegistry map[string]Document

func (m fixtureRegistry) List(context.Context) ([]Document, error) {
	out := make([]Document, 0, len(m))
	for _, d := range m {
		out = append(out, d)
	}
	return out, nil
}
func (m fixtureRegistry) Bind(_ context.Context, d Document) error {
	if m[d.Key] != (Document{}) && m[d.Key] != d {
		return ErrScope
	}
	m[d.Key] = d
	return nil
}

type scannerFunc func(context.Context) (Listing, error)

func (fn scannerFunc) Scan(ctx context.Context) (Listing, error) { return fn(ctx) }

type record struct {
	v     workspace.Revision
	bytes []byte
}
type fixtureStore struct {
	scope     workspace.Scope
	records   map[string]record
	ids, puts int
}

func (p *fixtureStore) Reserve(_ context.Context, s workspace.Scope) (string, error) {
	if s != p.scope {
		return "", ErrScope
	}
	p.ids++
	return fmt.Sprintf("object-%03d", p.ids), nil
}
func (p *fixtureStore) Create(_ context.Context, r workspace.Revision, src io.Reader) error {
	if r.Scope != p.scope || r.ObjectID != fmt.Sprintf("object-%03d", p.ids) {
		return ErrScope
	}
	if _, ok := p.records[r.ObjectID]; ok {
		return ErrScope
	}
	b, e := io.ReadAll(io.LimitReader(src, MaxDataSize+1))
	if e != nil {
		return e
	}
	h, n := content(b)
	if r.Content != (workspace.Content{SHA256: h, Size: n}) {
		return ErrScope
	}
	p.records[r.ObjectID] = record{r, b}
	p.puts++
	return nil
}
func (p *fixtureStore) Read(_ context.Context, s workspace.Scope, id string) (workspace.Revision, io.ReadCloser, error) {
	if s != p.scope {
		return workspace.Revision{}, nil, ErrScope
	}
	r, ok := p.records[id]
	if !ok {
		return workspace.Revision{}, nil, workspace.ErrObjectMissing
	}
	return r.v, io.NopCloser(bytes.NewReader(r.bytes)), nil
}
func (p *fixtureStore) Catalog(context.Context) (workspace.Catalog, error) {
	rs := make([]workspace.Revision, 0, len(p.records))
	for _, r := range p.records {
		rs = append(rs, r.v)
	}
	return workspace.NewCatalog(p.scope, true, rs)
}

// Fake editor data; real journal and receipt, but not a Windows apply claim.
type fixtureLocal struct {
	r *workspace.ReceiptLedger
	b []byte
}

func (p *fixtureLocal) edit(s string) { p.b = []byte(s) }
func (p *fixtureLocal) Read(context.Context) (workspace.Local, []byte, error) {
	r, e := p.r.Current()
	l := workspace.Local{Applied: r.ID, Present: p.b != nil}
	if p.b != nil {
		h, n := content(p.b)
		l.Content = workspace.Content{SHA256: h, Size: n}
	}
	return l, append([]byte(nil), p.b...), e
}
func (p *fixtureLocal) Apply(ctx context.Context, d workspace.Decision, body io.Reader) error {
	b, e := io.ReadAll(body)
	if e != nil {
		return e
	}
	cur, e := p.r.Current()
	if e != nil || cur.ID != d.ExpectedApplied {
		return ErrScope
	}
	if e = p.r.ConfirmApply(ctx, cur.ID, d.Head); e != nil {
		return e
	}
	p.b = b
	return nil
}
func (p *fixtureLocal) Resume(context.Context) error   { return nil }
func (p *fixtureLocal) CanPublish(j journal.Job) error { return p.r.CanPublish(j) }
func (p *fixtureLocal) ConfirmUpload(ctx context.Context, v workspace.Revision) error {
	return p.r.ConfirmUpload(ctx, v)
}

type fixturePeer struct {
	t               *testing.T
	path, key, acct string
	m               fixtureRegistry
	stores          map[string]*fixtureStore
	local           map[string]*fixtureLocal
	ends            map[string]*Endpoint
	names           []string
	incomplete      bool
	opens           int
	mu              sync.Mutex
}

func newFixturePeer(t *testing.T, m fixtureRegistry, stores map[string]*fixtureStore) *fixturePeer {
	path := t.TempDir()
	key, _ := content([]byte(path))
	acct, _ := content([]byte("fictional-account"))
	return &fixturePeer{t: t, path: path, key: key, acct: acct, m: m, stores: stores, local: map[string]*fixtureLocal{}, ends: map[string]*Endpoint{}}
}
func (p *fixturePeer) config(n int) Config {
	return Config{WorkspaceID: "workspace-qa", RootKey: p.key, AccountKey: p.acct, MaxActions: n, Registry: p.m,
		Scanner: scannerFunc(func(context.Context) (Listing, error) {
			return Listing{RootKey: p.key, Names: p.names, Complete: !p.incomplete}, nil
		}),
		Acquire: func(context.Context) (func(), error) {
			if !p.mu.TryLock() {
				return nil, ErrBusy
			}
			return p.mu.Unlock, nil
		},
		Open: p.open,
	}
}
func (p *fixturePeer) open(_ context.Context, d Document) (*Endpoint, error) {
	p.opens++
	if f := p.ends[d.Key]; f != nil {
		return f, nil
	}
	s := workspace.Scope{Workspace: "workspace-qa", Document: d.Key}
	folder := "r-" + d.Key
	b := workspace.LedgerBinding{Scope: s, AccountKey: p.acct, LocalRootKey: p.key, FolderID: folder}
	if p.stores[d.Key] == nil {
		p.stores[d.Key] = &fixtureStore{scope: s, records: map[string]record{}}
	}
	dir := filepath.Join(p.path, d.Key)
	if e := os.Mkdir(dir, 0700); e != nil {
		return nil, e
	}
	intent := filepath.Join(dir, "intents")
	if e := os.Mkdir(intent, 0700); e != nil {
		return nil, e
	}
	ledger, e := workspace.OpenReceiptLedger(filepath.Join(dir, "receipts"), b, true)
	if e != nil {
		return nil, e
	}
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		return nil, e
	}
	l := &fixtureLocal{r: ledger}
	out := &Endpoint{Binding: b, Journal: q, Provider: p.stores[d.Key], Local: l, IntentDir: intent}
	p.local[d.Key] = l
	p.ends[d.Key] = out
	return out, nil
}
func (p *fixturePeer) edit(d Document, s string) {
	p.t.Helper()
	if _, e := p.open(context.Background(), d); e != nil {
		p.t.Fatal(e)
	}
	p.local[d.Key].edit(s)
}
func (p *fixturePeer) mustCoordinator(n int) *Coordinator {
	p.t.Helper()
	c, e := New(p.config(n))
	if e != nil {
		p.t.Fatal(e)
	}
	return c
}
func (p *fixturePeer) mustRead(d Document, s string) {
	p.t.Helper()
	l := p.local[d.Key]
	if l == nil || string(l.b) != s {
		p.t.Fatalf("incorrect local content for %s", d.Name)
	}
}

func TestDocumentKeysAndNameFences(t *testing.T) {
	a, e := DocumentForName("Report 01.xlsx")
	b, e2 := DocumentForName("REPORT 01.XLSX")
	if e != nil || e2 != nil || a.Key != b.Key || len(a.Key) != 64 {
		t.Fatal("case alias mismatch")
	}
	for _, name := range []string{"", "../escape", "C:x", "book:ads", "x/y", "a.", "a ", "~$tmp.xlsx", "CON.txt", "COM0.pdf", "LPT9 .txt", "Vietnam-e\u0302\u0301.txt"} {
		if _, e := DocumentForName(name); !errors.Is(e, ErrScope) {
			t.Fatalf("unsafe name accepted: %q", name)
		}
	}
}

func TestPreflightRejectsIncompleteAndCollidingInventoryBeforeWrites(t *testing.T) {
	ctx := context.Background()
	m := fixtureRegistry{}
	p := newFixturePeer(t, m, map[string]*fixtureStore{})
	c := p.mustCoordinator(0)
	p.names = []string{"Report.txt", "report.TXT"}
	if _, e := c.Cycle(ctx); !errors.Is(e, ErrInventory) || len(m) != 0 || p.opens != 0 {
		t.Fatal("collision progressed", e)
	}
	p.names = []string{"Report.txt"}
	p.incomplete = true
	if _, e := c.Cycle(ctx); !errors.Is(e, ErrInventory) || len(m) != 0 || p.opens != 0 {
		t.Fatal("incomplete progressed", e)
	}
	p.incomplete = false
	for i := 0; i <= MaxDocuments; i++ {
		p.names = append(p.names, fmt.Sprintf("sample-%d.txt", i))
	}
	if _, e := c.Cycle(ctx); !errors.Is(e, ErrLimit) || len(m) != 0 || p.opens != 0 {
		t.Fatal("oversized progressed", e)
	}
}

func TestMultiDocumentSyncAndIndependentConflictHold(t *testing.T) {
	ctx := context.Background()
	m := fixtureRegistry{}
	cloud := map[string]*fixtureStore{}
	a := newFixturePeer(t, m, cloud)
	b := newFixturePeer(t, m, cloud)
	x, _ := DocumentForName("Alpha.txt")
	y, _ := DocumentForName("Beta.txt")
	a.names = []string{x.Name, y.Name}
	a.edit(x, "same")
	a.edit(y, "beta")
	ac, bc := a.mustCoordinator(0), b.mustCoordinator(0)
	if r, e := ac.Cycle(ctx); e != nil || r.Registered != 2 || r.Published != 2 {
		t.Fatalf("seed %+v %v", r, e)
	}
	if r, e := bc.Cycle(ctx); e != nil || r.Pulled != 2 {
		t.Fatalf("inventory discovery pull %+v %v", r, e)
	}
	b.mustRead(x, "same")
	b.mustRead(y, "beta")
	b.names = []string{x.Name, y.Name}
	a.edit(x, "left")
	b.edit(x, "rght")
	if r, e := ac.Cycle(ctx); e != nil || r.Published != 1 {
		t.Fatalf("left %+v %v", r, e)
	}
	if r, e := bc.Cycle(ctx); e != nil || r.Published != 1 {
		t.Fatalf("right %+v %v", r, e)
	}

	a.edit(x, "keep")
	b.edit(y, "next")
	if r, e := bc.Cycle(ctx); e != nil || r.Published != 1 || r.Conflicts != 1 {
		t.Fatalf("isolated publish %+v %v", r, e)
	}
	if r, e := ac.Cycle(ctx); e != nil || r.Pulled != 1 || r.Conflicts != 1 {
		t.Fatalf("isolated pull %+v %v", r, e)
	}
	a.mustRead(x, "keep")
	b.mustRead(x, "rght")
	a.mustRead(y, "next")
	if cloud[x.Key].puts != 3 || cloud[y.Key].puts != 2 {
		t.Fatal("conflict wrote, or healthy doc failed")
	}
	b.local[y.Key].b = nil
	if r, e := bc.Cycle(ctx); e != nil || r.HeldMissing != 1 || r.Conflicts != 1 || cloud[y.Key].puts != 2 {
		t.Fatalf("local delete propagated %+v %v", r, e)
	}
}

func TestActionsRoundRobinAndOwnerFence(t *testing.T) {
	ctx := context.Background()
	p := newFixturePeer(t, fixtureRegistry{}, map[string]*fixtureStore{})
	x, _ := DocumentForName("X.txt")
	y, _ := DocumentForName("Y.txt")
	p.edit(x, "x")
	p.edit(y, "y")
	p.names = []string{x.Name, y.Name}
	c := p.mustCoordinator(1)
	p.mu.Lock()
	if _, e := c.Cycle(ctx); !errors.Is(e, ErrBusy) {
		t.Fatal("owner bypass", e)
	}
	p.mu.Unlock()
	for i := 0; i < 2; i++ {
		r, e := c.Cycle(ctx)
		if e != nil || r.Deferred != 1 || r.Published != 1 {
			t.Fatalf("cycle %d: %+v %v", i, r, e)
		}
	}
	if p.stores[x.Key].puts != 1 || p.stores[y.Key].puts != 1 {
		t.Fatal("scheduler starved a file")
	}
}

func TestWorkerCancelsAfterOneCycle(t *testing.T) {
	p := newFixturePeer(t, fixtureRegistry{}, map[string]*fixtureStore{})
	c := p.mustCoordinator(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls int
	e := c.Run(ctx, time.Second, func(Report, error) { calls++; cancel() })
	if !errors.Is(e, context.Canceled) || calls != 1 {
		t.Fatalf("bad lifecycle: cycles %d error %v", calls, e)
	}
}
