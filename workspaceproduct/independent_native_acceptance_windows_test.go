//go:build windows

package workspaceproduct_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"hnd/clouddrive/journal"
	"hnd/clouddrive/workspace"
	product "hnd/clouddrive/workspaceproduct"
)

const qaWorkspace = "native-product-assurance"
const qaText = "lesson-notes.txt"
const qaCSV = "report.csv"
const qaEmpty = "empty.txt"

var qaReplyLost = errors.New("synthetic reply lost after fake store commit")

func qaSum(b []byte) workspace.Content {
	h := sha256.Sum256(b)
	return workspace.Content{SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))}
}

type qaInventory struct{ docs map[string]product.Document }

func (r *qaInventory) List(_ context.Context) ([]product.Document, error) {
	list := make([]product.Document, 0, len(r.docs))
	for _, d := range r.docs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	return list, nil
}
func (r *qaInventory) Bind(_ context.Context, d product.Document) error {
	if existing, ok := r.docs[d.Key]; ok && existing != d {
		return errors.New("fixture namespace collision")
	}
	r.docs[d.Key] = d
	return nil
}

type qaRemoteObject struct {
	meta workspace.Revision
	data []byte
}
type qaDocCloud struct {
	scope           workspace.Scope
	objects         map[string]qaRemoteObject
	reserves, posts int
	dropNextReply   bool
}

func (s *qaDocCloud) Reserve(_ context.Context, scope workspace.Scope) (string, error) {
	if s.scope != scope {
		return "", errors.New("fixture received wrong document scope")
	}
	s.reserves++
	return fmt.Sprintf("obj-%s-%d", scope.Document, s.reserves), nil
}
func (s *qaDocCloud) Create(_ context.Context, r workspace.Revision, src io.Reader) error {
	if r.Scope != s.scope {
		return errors.New("fixture create wrong scope")
	}
	s.posts++
	if _, ok := s.objects[r.ObjectID]; ok {
		return errors.New("duplicate immutable object")
	}
	b, e := io.ReadAll(src)
	if e != nil || qaSum(b) != r.Content {
		return errors.New("wrong frozen bytes")
	}
	s.objects[r.ObjectID] = qaRemoteObject{r, b}
	if s.dropNextReply {
		s.dropNextReply = false
		return qaReplyLost
	}
	return nil
}
func (s *qaDocCloud) Read(_ context.Context, scope workspace.Scope, id string) (workspace.Revision, io.ReadCloser, error) {
	if scope != s.scope {
		return workspace.Revision{}, nil, errors.New("fixture read wrong scope")
	}
	r, ok := s.objects[id]
	if !ok {
		return workspace.Revision{}, nil, workspace.ErrObjectMissing
	}
	return r.meta, io.NopCloser(bytes.NewReader(r.data)), nil
}
func (s *qaDocCloud) Catalog(_ context.Context) (workspace.Catalog, error) {
	rs := make([]workspace.Revision, 0, len(s.objects))
	for _, r := range s.objects {
		rs = append(rs, r.meta)
	}
	return workspace.NewCatalog(s.scope, true, rs)
}
func (s *qaDocCloud) has(body string) bool {
	for _, o := range s.objects {
		if string(o.data) == body {
			return true
		}
	}
	return false
}

type qaWorld struct {
	requireExtensionForAutoEnrollment bool
	registry                          *qaInventory
	stores                            map[string]*qaDocCloud
}

func qaNewWorld() *qaWorld {
	return &qaWorld{registry: &qaInventory{docs: map[string]product.Document{}}, stores: map[string]*qaDocCloud{}}
}
func (w *qaWorld) store(scope workspace.Scope) *qaDocCloud {
	if s, ok := w.stores[scope.Document]; ok {
		return s
	}
	s := &qaDocCloud{scope: scope, objects: map[string]qaRemoteObject{}}
	w.stores[scope.Document] = s
	return s
}
func (w *qaWorld) storeForName(t *testing.T, name string) *qaDocCloud {
	t.Helper()
	d, e := product.DocumentForName(name)
	if e != nil {
		t.Fatal(e)
	}
	s := w.stores[d.Key]
	if s == nil {
		t.Fatal("file did not get a scoped provider", name)
	}
	return s
}

type qaPeer struct {
	t     *testing.T
	home  string
	local *workspace.ProductLocal
	coord *product.Coordinator
}

func (w *qaWorld) openPeer(t *testing.T, home string, create bool) *qaPeer {
	t.Helper()
	var host *workspace.ProductLocal
	var e error
	if create {
		host, e = workspace.CreateProductLocal(home, qaWorkspace)
	} else {
		host, e = workspace.OpenProductLocal(home, qaWorkspace)
	}
	if e != nil {
		t.Fatal(e)
	}
	p := &qaPeer{t: t, home: home, local: host}
	leaseDir := filepath.Join(home, "qa-owner")
	if create {
		if e = os.Mkdir(leaseDir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.Mkdir(filepath.Join(home, "qa-queue"), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(home, "qa-editor-marker"), []byte("native-editor-fixture-v1"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	key, e := workspace.GuardedLocalRootKey(leaseDir)
	if e != nil {
		t.Fatal(e)
	}
	lease := product.NTFSLease{Dir: leaseDir, RootKey: key}
	cfg := product.Config{
		WorkspaceID: qaWorkspace, RootKey: host.LocalRootKey(), AccountKey: qaSum([]byte("synthetic-principal")).SHA256,
		Scanner:  &product.NTFSScanner{Dir: host.WorkDir(), RootKey: host.LocalRootKey()},
		Registry: w.registry, MaxActions: 32,
		RequireExtensionForAutoEnrollment: w.requireExtensionForAutoEnrollment,
		Acquire:                           lease.Acquire,
		Open: func(_ context.Context, d product.Document) (*product.Endpoint, error) {
			qroot := filepath.Join(home, "qa-queue", d.Key)
			marker := filepath.Join(qroot, "ready")
			_, st := os.Stat(marker)
			initialize := errors.Is(st, os.ErrNotExist)
			if st != nil && !initialize {
				return nil, st
			}
			binding := workspace.LedgerBinding{Scope: workspace.Scope{Workspace: qaWorkspace, Document: d.Key},
				AccountKey: qaSum([]byte("synthetic-principal")).SHA256, FolderID: "fixture-folder", LocalRootKey: host.LocalRootKey()}
			l, e := host.OpenDocument(d.Name, binding, initialize)
			if e != nil {
				return nil, e
			}
			j, e := journal.Open(filepath.Join(qroot, "journal"))
			if e != nil {
				return nil, e
			}
			intent := filepath.Join(qroot, "intents")
			if e = os.MkdirAll(intent, 0700); e != nil {
				return nil, e
			}
			if initialize {
				if e = os.WriteFile(marker, []byte("ready"), 0600); e != nil {
					return nil, e
				}
			}
			return &product.Endpoint{Binding: binding, Journal: j, IntentDir: intent, Provider: w.store(binding.Scope), Local: l}, nil
		},
	}
	p.coord, e = product.New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func (p *qaPeer) cycle() product.Report {
	p.t.Helper()
	r, e := p.coord.Cycle(context.Background())
	if e != nil {
		p.t.Fatalf("cycle failed: %+v %v", r, e)
	}
	if r.Deferred != 0 {
		time.Sleep(850 * time.Millisecond)
		newer, er := p.coord.Cycle(context.Background())
		if er != nil {
			p.t.Fatalf("settled cycle failed: %+v %v", newer, er)
		}
		newer.Published += r.Published
		newer.Pulled += r.Pulled
		newer.Registered += r.Registered
		return newer
	}
	return r
}
func (p *qaPeer) path(name string) string { return filepath.Join(p.local.WorkDir(), name) }
func (p *qaPeer) write(name, body string) {
	p.t.Helper()
	if e := os.WriteFile(p.path(name), []byte(body), 0600); e != nil {
		p.t.Fatal(e)
	}
}
func (p *qaPeer) check(name, body string) {
	p.t.Helper()
	b, e := os.ReadFile(p.path(name))
	if e != nil || string(b) != body {
		p.t.Fatalf("%s bytes=%q expected=%q err=%v", name, b, body, e)
	}
}

func TestIndependentProductEditorProcess(t *testing.T) {
	// This helper executes only under its parent test with the exact test marker, names and sample values.
	home, op := os.Getenv("HND_QA_NATIVE_EDITOR_DIR"), os.Getenv("HND_QA_NATIVE_EDITOR_OP")
	if home == "" || op == "" {
		return
	}
	marker, e := os.ReadFile(filepath.Join(home, "qa-editor-marker"))
	if e != nil || string(marker) != "native-editor-fixture-v1" {
		t.Fatal("external editor was not given a QA fixture")
	}
	file, body := qaText, "from-B"
	switch op {
	case "text-from-b":
	case "csv-from-a":
		file, body = qaCSV, "a,333\r\n"
	case "replace-latest":
		file, body = qaCSV, "a,444\r\n"
	default:
		t.Fatal("invalid scripted editor mode")
	}
	dir := filepath.Join(home, "Files")
	target := filepath.Join(dir, file)
	old, e := os.Stat(target)
	if e != nil || !old.Mode().IsRegular() || old.Size() != int64(len(body)) {
		t.Fatalf("not a same-length ordinary save: %v", e)
	}
	f, e := os.CreateTemp(dir, "office-save-*.tmp")
	if e != nil {
		t.Fatal(e)
	}
	defer os.Remove(f.Name())
	if _, e = f.WriteString(body); e != nil {
		t.Fatal(e)
	}
	if e = errors.Join(f.Sync(), f.Close()); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(f.Name(), target); e != nil {
		t.Fatal(e)
	}
	if e = os.Chtimes(target, time.Now(), old.ModTime()); e != nil {
		t.Fatal(e)
	}
	got, e := os.Stat(target)
	if e != nil || got.Size() != old.Size() || !got.ModTime().Equal(old.ModTime()) {
		t.Fatalf("size/mtime detector was not challenged: %v", e)
	}
}
func (p *qaPeer) editor(op string) {
	p.t.Helper()
	exe, e := os.Executable()
	if e != nil {
		p.t.Fatal(e)
	}
	proc := exec.Command(exe, "-test.run=^TestIndependentProductEditorProcess$")
	proc.Env = append(os.Environ(), "HND_QA_NATIVE_EDITOR_DIR="+p.home, "HND_QA_NATIVE_EDITOR_OP="+op)
	if out, e := proc.CombinedOutput(); e != nil {
		p.t.Fatalf("native editor %s failed: %s (%v)", op, out, e)
	}
}

func TestIndependentWin10ProductOrdinaryMultiFileTwoWay(t *testing.T) {
	w := qaNewWorld()
	top := t.TempDir()
	a := w.openPeer(t, filepath.Join(top, "source-a"), true)
	b := w.openPeer(t, filepath.Join(top, "source-b"), true)
	safe := filepath.Join(top, "out-of-workspace.txt")
	if e := os.WriteFile(safe, []byte("out-of-scope"), 0600); e != nil {
		t.Fatal(e)
	}
	a.write(qaText, "from-A")
	a.write(qaCSV, "a,111\r\n")
	a.write(qaEmpty, "")
	if r := a.cycle(); r.Published != 3 || r.Failed != 0 {
		t.Fatalf("first three writes: %+v", r)
	}
	if r := b.cycle(); r.Pulled != 3 || r.Failed != 0 {
		t.Fatalf("remote-only inventory discovery/first materialization: %+v", r)
	}
	for name, body := range map[string]string{qaText: "from-A", qaCSV: "a,111\r\n", qaEmpty: ""} {
		b.check(name, body)
	}

	// Disjoint edits made independently from a separate real process preserve old length + write time.
	b.editor("text-from-b")
	a.editor("csv-from-a")
	if r := a.cycle(); r.Published != 1 || r.Failed != 0 {
		t.Fatalf("A same-size CSV not recognized: %+v", r)
	}
	if r := b.cycle(); r.Published != 1 || r.Pulled != 1 || r.Failed != 0 {
		t.Fatalf("B independent save and pull: %+v", r)
	}
	if r := a.cycle(); r.Pulled != 1 || r.Failed != 0 {
		t.Fatalf("A didn't receive B edit: %+v", r)
	}
	for _, p := range []*qaPeer{a, b} {
		p.check(qaText, "from-B")
		p.check(qaCSV, "a,333\r\n")
		p.check(qaEmpty, "")
	}
	note, csv := w.storeForName(t, qaText), w.storeForName(t, qaCSV)
	if note.posts != 2 || csv.posts != 2 || !note.has("from-A") || !note.has("from-B") || !csv.has("a,111\r\n") || !csv.has("a,333\r\n") {
		t.Fatal("immutable revision membership crossed files or a version disappeared")
	}

	// Separate peer state reconstructed from disk; no extra outgoing copies.
	a = w.openPeer(t, a.home, false)
	b = w.openPeer(t, b.home, false)
	if r := a.cycle(); r.Published != 0 || r.Pulled != 0 || r.Failed != 0 || r.Unchanged != 3 {
		t.Fatalf("A restart echoed or lost data: %+v", r)
	}
	if r := b.cycle(); r.Published != 0 || r.Pulled != 0 || r.Failed != 0 || r.Unchanged != 3 {
		t.Fatalf("B restart echoed or lost data: %+v", r)
	}
	if e := os.Rename(a.path(qaText), filepath.Join(top, "keep-local-copy.txt")); e != nil {
		t.Fatal(e)
	}
	if r := a.cycle(); r.HeldMissing != 1 || r.Published != 0 || r.Pulled != 0 || r.Failed != 0 {
		t.Fatalf("local move propagated or was restored: %+v", r)
	}
	b.check(qaText, "from-B")
	if raw, e := os.ReadFile(safe); e != nil || string(raw) != "out-of-scope" {
		t.Fatal("outside path changed", e)
	}
}

func TestIndependentWin10ProductConflictLeavesOtherDocumentLive(t *testing.T) {
	w := qaNewWorld()
	top := t.TempDir()
	a := w.openPeer(t, filepath.Join(top, "source-a"), true)
	b := w.openPeer(t, filepath.Join(top, "source-b"), true)
	a.write(qaText, "from-A")
	a.write(qaCSV, "a,111\r\n")
	a.cycle()
	b.cycle()
	a.write(qaText, "fork-A")
	b.write(qaText, "fork-B")
	a.cycle()
	b.cycle()
	note := w.storeForName(t, qaText)
	if note.posts != 3 || !note.has("fork-A") || !note.has("fork-B") {
		t.Fatal("concurrent same-size versions were not kept as separate immutable siblings")
	}
	a.check(qaText, "fork-A")
	b.check(qaText, "fork-B")
	a.write(qaText, "later!")
	a.editor("csv-from-a")
	if r := a.cycle(); r.Conflicts != 1 || r.Published != 1 || r.Failed != 0 {
		t.Fatalf("conflict didn't freeze only its own document: %+v", r)
	}
	if r := b.cycle(); r.Conflicts != 1 || r.Pulled != 1 || r.Failed != 0 {
		t.Fatalf("healthy doc couldn't receive while its neighbor conflicted: %+v", r)
	}
	if note.posts != 3 {
		t.Fatal("conflicted file published again")
	}
	a.check(qaText, "later!")
	b.check(qaText, "fork-B")
	b.check(qaCSV, "a,333\r\n")
}

func TestIndependentWin10ProductRejectsUnsafeRootsAndNames(t *testing.T) {
	for _, name := range []string{"C:report.csv", "../report.csv", "report.csv:extra", "CON.txt", "LPT1.txt", "note. ", "b├ái tß║¡p.txt"} {
		if _, e := product.DocumentForName(name); e == nil || workspace.ValidateProductFilename(name) == nil {
			t.Fatalf("unsafe or currently unsupported name accepted: %q", name)
		}
	}
	root := t.TempDir()
	existing := filepath.Join(root, "already-existing")
	if e := os.Mkdir(existing, 0700); e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(existing, "do-not-touch.txt")
	if e := os.WriteFile(marker, []byte("stay"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := workspace.CreateProductLocal(existing, qaWorkspace); e == nil {
		t.Fatal("preexisting ordinary directory adopted")
	}
	if _, e := workspace.OpenProductLocal(existing, qaWorkspace); e == nil {
		t.Fatal("unbound ordinary directory opened")
	}
	entries, e := os.ReadDir(existing)
	if e != nil || len(entries) != 1 || entries[0].Name() != "do-not-touch.txt" {
		t.Fatal("unsupported root was modified", e)
	}
	if raw, e := os.ReadFile(marker); e != nil || string(raw) != "stay" {
		t.Fatal("ordinary user bytes changed", e)
	}
	a, e := product.DocumentForName("Readme.txt")
	if e != nil {
		t.Fatal(e)
	}
	b, e := product.DocumentForName("README.TXT")
	// Case-equivalent supported names must never become two logical documents.
	if e == nil && !strings.EqualFold(a.Key, b.Key) {
		t.Fatal("ASCII case became a second writable record")
	}
}

func TestIndependentWin10ProductRestartKeepsLaterEditorSave(t *testing.T) {
	w := qaNewWorld()
	top := t.TempDir()
	a := w.openPeer(t, filepath.Join(top, "source-a"), true)
	b := w.openPeer(t, filepath.Join(top, "source-b"), true)
	a.write(qaCSV, "a,111\r\n")
	d, e := product.DocumentForName(qaCSV)
	if e != nil {
		t.Fatal(e)
	}
	provider := w.store(workspace.Scope{Workspace: qaWorkspace, Document: d.Key})
	provider.dropNextReply = true
	r, _ := a.coord.Cycle(context.Background())
	if r.Deferred != 0 {
		time.Sleep(850 * time.Millisecond)
		r, _ = a.coord.Cycle(context.Background())
	}
	if r.Published != 0 || provider.posts != 1 || provider.reserves != 1 || !provider.has("a,111\r\n") {
		t.Fatalf("fake persisted write with lost reply was not simulated: %+v", r)
	}
	a.editor("replace-latest")
	a = w.openPeer(t, a.home, false)
	for i := 0; i < 3; i++ {
		a.cycle()
	}
	a.check(qaCSV, "a,444\r\n")
	if provider.posts != 2 || provider.reserves != 2 || len(provider.objects) != 2 || !provider.has("a,111\r\n") || !provider.has("a,444\r\n") {
		t.Fatal("restart duplicated an upload or lost an editor save", provider.posts, provider.reserves, len(provider.objects))
	}
	b.cycle()
	b.check(qaCSV, "a,444\r\n")
}

func TestIndependentWin10ProductBusyEditorKeepsLocalAndRemoteEdits(t *testing.T) {
	w := qaNewWorld()
	top := t.TempDir()
	a := w.openPeer(t, filepath.Join(top, "source-a"), true)
	b := w.openPeer(t, filepath.Join(top, "source-b"), true)
	a.write(qaText, "from-A")
	a.cycle()
	b.cycle()
	a.write(qaText, "remote")
	a.cycle()
	active, e := os.OpenFile(b.path(qaText), os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer active.Close()
	r, _ := b.coord.Cycle(context.Background())
	if r.Pulled != 0 {
		t.Fatalf("coordinator replaced a file held open by an editor: %+v", r)
	}
	old := make([]byte, len("from-A"))
	if _, e = active.ReadAt(old, 0); e != nil || string(old) != "from-A" {
		t.Fatalf("editor's open bytes were not preserved: %q %v", old, e)
	}
	if _, e = active.WriteAt([]byte("editor"), 0); e != nil {
		t.Fatal(e)
	}
	if e = errors.Join(active.Sync(), active.Close()); e != nil {
		t.Fatal(e)
	}
	b.cycle()
	a.check(qaText, "remote")
	b.check(qaText, "editor")
	cloud := w.storeForName(t, qaText)
	if cloud.posts != 3 || !cloud.has("remote") || !cloud.has("editor") {
		t.Fatal("two writers did not preserve both versions")
	}
}

func TestVietnameseWorkspaceNativeRoundtrip(t *testing.T) {
	w := qaNewWorld()
	a := w.openPeer(t, filepath.Join(t.TempDir(), "fixture-a"), true)
	b := w.openPeer(t, filepath.Join(t.TempDir(), "fixture-b"), true)
	const file = "Đề kiểm tra Khoa học 6.txt"
	a.write(file, "Học kỳ I")
	if r := a.cycle(); r.Published != 1 {
		t.Fatal(r)
	}
	if r := b.cycle(); r.Pulled != 1 {
		t.Fatal(r)
	}
	b.check(file, "Học kỳ I")
	b.write(file, "Học kỳ II")
	if r := b.cycle(); r.Published != 1 {
		t.Fatal(r)
	}
	if r := a.cycle(); r.Pulled != 1 {
		t.Fatal(r)
	}
	a.check(file, "Học kỳ II")
}

func TestIndependentWin10ProductSkipsUnsupportedFilesWithoutChangingThem(t *testing.T) {
	w := qaNewWorld()
	a := w.openPeer(t, filepath.Join(t.TempDir(), "fixture-a"), true)
	const unicodeName = "ba\u0300i ta\u0323p.txt"
	a.write("supported.txt", "normal")
	a.write(unicodeName, "preserve-user-file")
	if e := os.Mkdir(a.path("nested"), 0700); e != nil {
		t.Fatal(e)
	}
	child := filepath.Join(a.path("nested"), "not-in-flat-scope.txt")
	if e := os.WriteFile(child, []byte("preserve-nested-file"), 0600); e != nil {
		t.Fatal(e)
	}
	r := a.cycle()
	if r.Published != 1 || r.Skipped != 2 || len(w.stores) != 1 || len(w.registry.docs) != 1 {
		t.Fatalf("unsupported/native scan was not isolated: %+v", r)
	}
	a.check(unicodeName, "preserve-user-file")
	if raw, e := os.ReadFile(child); e != nil || string(raw) != "preserve-nested-file" {
		t.Fatal("nested ordinary file was changed", e)
	}
}

func TestIndependentWin10ProductDoesNotEnrollEditorTemporaries(t *testing.T) {
	w := qaNewWorld()
	a := w.openPeer(t, filepath.Join(t.TempDir(), "fixture-a"), true)
	a.write("office-save-123.tmp", "internal editor content")
	a.write("~$word.docx", "private lock marker")
	a.write("board.txt", "first")
	r, e := a.coord.Cycle(context.Background())
	if e != nil || r.Published != 0 || r.Deferred != 1 || r.Skipped != 2 || len(w.registry.docs) != 0 || len(w.stores) != 0 {
		t.Fatalf("initial discovery committed unstable/temporary files: %+v %v", r, e)
	}
	a.write("board.txt", "later")
	r, e = a.coord.Cycle(context.Background())
	if e != nil || r.Published != 0 || r.Deferred != 1 || len(w.registry.docs) != 0 {
		t.Fatalf("early copy became durable: %+v %v", r, e)
	}
	time.Sleep(850 * time.Millisecond)
	r = a.cycle()
	if r.Published != 1 || r.Skipped != 2 || len(w.registry.docs) != 1 || len(w.stores) != 1 || !w.storeForName(t, "board.txt").has("later") {
		t.Fatalf("only final stable user file should sync: %+v", r)
	}
	a.check("office-save-123.tmp", "internal editor content")
	a.check("~$word.docx", "private lock marker")
}

func TestIndependentWin10ProductDoesNotRegisterUnsafeUnknownNames(t *testing.T) {
	w := qaNewWorld()
	root := t.TempDir()
	a := w.openPeer(t, filepath.Join(root, "fixture-a"), true)
	outside := filepath.Join(root, "outside-untouched.txt")
	if e := os.WriteFile(outside, []byte("outside-safe"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(outside, a.path("hardlink.txt")); e != nil {
		t.Fatal(e)
	}
	a.write("busy.txt", "editor-handle")
	f, e := os.OpenFile(a.path("busy.txt"), os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for i := 0; i < 2; i++ {
		r, _ := a.coord.Cycle(context.Background())
		if r.Published != 0 || len(w.registry.docs) != 0 || len(w.stores) != 0 {
			t.Fatalf("unreadable or linked file reached cloud registration: %+v", r)
		}
		if i == 0 {
			time.Sleep(850 * time.Millisecond)
		}
	}
	if r, e := os.ReadFile(outside); e != nil || string(r) != "outside-safe" {
		t.Fatal("outside bytes changed", e)
	}
}
