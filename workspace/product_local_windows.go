//go:build windows

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/journal"
)

const MaxProductDocuments = 64
const MaxProductFileBytes = guardedLimit
const productRecoveryLimit = 256 << 20

var ErrProductLocal = errors.New("local workspace is busy, missing, or not the enrolled app-created directory")
var ErrProductFilename = errors.New("unsupported flat workspace file name")
var ErrProductRecoveryFull = errors.New("local recovery storage is full; no working bytes were moved")

// ValidateProductFilename limits the first integration to flat, portable ASCII
// names. Windows reserved device basenames, case aliases, ADS, path traversal,
// and generated short-name aliases are excluded.
func ValidateProductFilename(name string) error {
	if len(name) < 1 || len(name) > 100 || strings.TrimRight(name, " .") != name {
		return ErrProductFilename
	}
	isAlnum := func(c byte) bool {
		return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
	}
	if !isAlnum(name[0]) {
		return ErrProductFilename
	}
	for i := range len(name) {
		c := name[i]
		if !isAlnum(c) && c != ' ' && c != '.' && c != '_' && c != '-' {
			return ErrProductFilename
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return ErrProductFilename
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) &&
		base[3] >= '0' && base[3] <= '9' {
		return ErrProductFilename
	}
	return nil
}

type productBinding struct {
	Workspace, Root, Work, State string
}

type productClaim struct {
	Name, DocRootKey, ReceiptKey string
	Binding                      LedgerBinding
}

// ProductLocal manages finitely many logical documents in a fresh app-created
// NTFS work directory. Private state is a sibling, not a sync target. Callers
// must run a single sync owner and serialize remote/journal work per document;
// this layer fences native mutations and immutable receipts independently.
type ProductLocal struct {
	dir string
	b   productBinding
}

type ProductDocument struct {
	p     *ProductLocal
	claim productClaim
	stop  func(string) error // native crash tests only
}

type productOpen struct {
	root, work, state *guardedDir
	lock              windows.Handle
}

func (p productOpen) close() {
	if p.lock != windows.InvalidHandle {
		_ = windows.CloseHandle(p.lock)
	}
	for _, d := range []*guardedDir{p.state, p.work, p.root} {
		if d != nil {
			d.close()
		}
	}
}

func createProductDir(path string) error {
	if !filepath.IsAbs(path) || ValidateProductFilename(filepath.Base(path)) != nil {
		return ErrProductLocal
	}
	parent, e := openGuardedDir(filepath.Dir(path))
	if e != nil {
		return ErrProductLocal
	}
	defer parent.close()
	tok, e := windows.OpenCurrentProcessToken()
	if e != nil {
		return ErrProductLocal
	}
	defer tok.Close()
	who, e := tok.GetTokenUser()
	if e != nil {
		return ErrProductLocal
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + who.User.Sid.String() + ")")
	if e != nil {
		return ErrProductLocal
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	n, e := windows.UTF16PtrFromString(filepath.Join(parent.path, filepath.Base(path)))
	if e != nil || windows.CreateDirectory(n, &attrs) != nil {
		return ErrProductLocal
	}
	return nil
}

func CreateProductLocal(dir, workspaceID string) (*ProductLocal, error) {
	if !identifier.MatchString(workspaceID) || createProductDir(dir) != nil {
		return nil, ErrProductLocal
	}
	p := &ProductLocal{dir: filepath.Clean(dir)}
	root, e := openGuardedDir(p.dir)
	if e != nil {
		return nil, ErrProductLocal
	}
	defer root.close()
	for _, name := range []string{"Files", "HND-State"} {
		if e = os.Mkdir(filepath.Join(root.path, name), 0700); e != nil {
			return nil, ErrProductLocal
		}
	}
	o, e := p.lock(true)
	if e != nil {
		return nil, e
	}
	defer o.close()
	p.b = productBinding{workspaceID, o.root.key, o.work.key, o.state.key}
	if e = writeGuardedRecord(filepath.Join(o.state.path, "workspace.json"), p.b); e != nil {
		return nil, ErrProductLocal // failed enrollment is not reusable
	}
	return p, nil
}

func OpenProductLocal(dir, workspaceID string) (*ProductLocal, error) {
	if !identifier.MatchString(workspaceID) {
		return nil, ErrProductLocal
	}
	p := &ProductLocal{dir: filepath.Clean(dir)}
	o, e := p.lock(false)
	if e != nil {
		return nil, e
	}
	defer o.close()
	var actual productBinding
	if readGuardedRecord(filepath.Join(o.state.path, "workspace.json"), &actual) != nil ||
		actual != (productBinding{workspaceID, o.root.key, o.work.key, o.state.key}) {
		return nil, ErrProductLocal
	}
	p.b = actual
	if _, e = p.claims(o); e != nil {
		return nil, e
	}
	return p, nil
}

func (p *ProductLocal) WorkDir() string      { return filepath.Join(p.dir, "Files") }
func (p *ProductLocal) LocalRootKey() string { return p.b.Work }

func (p *ProductLocal) lock(create bool) (o productOpen, err error) {
	o.lock = windows.InvalidHandle
	defer func() {
		if err != nil {
			o.close()
		}
	}()
	paths := []string{p.dir, p.WorkDir(), filepath.Join(p.dir, "HND-State")}
	dirs := []**guardedDir{&o.root, &o.work, &o.state}
	for i, path := range paths {
		if *dirs[i], err = openGuardedDir(path); err != nil {
			return o, ErrProductLocal
		}
	}
	if o.root.volume != o.work.volume || o.root.volume != o.state.volume ||
		!strings.EqualFold(filepath.Dir(o.work.path), o.root.path) ||
		!strings.EqualFold(filepath.Dir(o.state.path), o.root.path) {
		return o, ErrProductLocal
	}
	n, e := windows.UTF16PtrFromString(filepath.Join(o.state.path, "workspace.lock"))
	if e != nil {
		return o, ErrProductLocal
	}
	mode := uint32(windows.OPEN_EXISTING)
	if create {
		mode = windows.CREATE_NEW
	}
	o.lock, err = windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, mode, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return o, ErrProductLocal
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(o.lock, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return o, ErrProductLocal
	}
	if p.b != (productBinding{}) {
		var b productBinding
		if readGuardedRecord(filepath.Join(o.state.path, "workspace.json"), &b) != nil ||
			p.b != b || b.Root != o.root.key || b.Work != o.work.key || b.State != o.state.key {
			return o, ErrProductLocal
		}
	}
	return o, nil
}

func productClaimName(id string) string { return "claim-" + id + ".json" }

func (p *ProductLocal) claims(o productOpen) (map[string]productClaim, error) {
	list, e := os.ReadDir(o.state.path)
	if e != nil || len(list) > 8+MaxProductDocuments*2 {
		return nil, ErrProductLocal
	}
	out := map[string]productClaim{}
	names := map[string]bool{}
	docDirs := map[string]bool{}
	account := ""
	for _, entry := range list {
		n := entry.Name()
		id, suffix := strings.CutSuffix(strings.TrimPrefix(n, "claim-"), ".json")
		if !strings.HasPrefix(n, "claim-") {
			if n == "workspace.json" || n == "workspace.lock" || strings.HasPrefix(n, "record-") {
				continue
			}
			if id, found := strings.CutPrefix(n, "doc-"); found && identifier.MatchString(id) && entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
				docDirs[id] = true
				continue
			}
			return nil, ErrProductLocal
		}
		var c productClaim
		if !suffix || !identifier.MatchString(id) || readGuardedRecord(filepath.Join(o.state.path, n), &c) != nil ||
			ValidateProductFilename(c.Name) != nil || !digest.MatchString(c.DocRootKey) || !digest.MatchString(c.ReceiptKey) ||
			!validLedgerBinding(c.Binding) || c.Binding.Scope != (Scope{p.b.Workspace, id}) || c.Binding.LocalRootKey != p.b.Work ||
			names[strings.ToLower(c.Name)] || len(out) >= MaxProductDocuments {
			return nil, ErrProductLocal
		}
		// Windows document-state files themselves are case-insensitive too.
		for prior := range out {
			if strings.EqualFold(prior, id) {
				return nil, ErrProductLocal
			}
		}
		if account != "" && c.Binding.AccountKey != account {
			return nil, ErrProductLocal
		}
		account = c.Binding.AccountKey
		names[strings.ToLower(c.Name)] = true
		out[id] = c
	}
	if len(docDirs) != len(out) {
		return nil, ErrProductLocal // a missing claim never releases its file name
	}
	for id := range out {
		if !docDirs[id] {
			return nil, ErrProductLocal
		}
	}
	return out, nil
}

// OpenDocument explicitly enrolls a flat name or reopens its exact persisted
// claim. Creating a claim never creates, adopts, or overwrites working bytes.
func (p *ProductLocal) OpenDocument(name string, b LedgerBinding, initialize bool) (*ProductDocument, error) {
	if ValidateProductFilename(name) != nil {
		return nil, ErrProductFilename
	}
	if !validLedgerBinding(b) || b.Scope.Workspace != p.b.Workspace || b.LocalRootKey != p.b.Work {
		return nil, ErrProductLocal
	}
	o, e := p.lock(false)
	if e != nil {
		return nil, e
	}
	defer o.close()
	claims, e := p.claims(o)
	if e != nil {
		return nil, e
	}
	c, exists := claims[b.Scope.Document]
	if !initialize {
		if !exists || c.Name != name || c.Binding != b {
			return nil, ErrProductLocal
		}
		d := &ProductDocument{p: p, claim: c}
		doc, receipts, _, e := d.state(o)
		if e != nil {
			return nil, e
		}
		doc.close()
		receipts.close()
		return d, nil
	}
	if exists || len(claims) >= MaxProductDocuments {
		return nil, ErrProductLocal
	}
	for id, prior := range claims {
		if strings.EqualFold(prior.Name, name) || strings.EqualFold(id, b.Scope.Document) || prior.Binding.AccountKey != b.AccountKey {
			return nil, ErrProductLocal
		}
	}
	docPath := filepath.Join(p.dir, "HND-State", "doc-"+b.Scope.Document)
	if e = os.Mkdir(docPath, 0700); e != nil {
		return nil, ErrProductLocal
	}
	doc, e := openGuardedDir(docPath)
	if e != nil {
		return nil, ErrProductLocal
	}
	defer doc.close()
	receiptPath := filepath.Join(docPath, "receipts")
	if _, e = OpenReceiptLedger(receiptPath, b, true); e != nil {
		return nil, ErrProductLocal
	}
	r, e := openGuardedDir(receiptPath)
	if e != nil {
		return nil, ErrProductLocal
	}
	defer r.close()
	c = productClaim{name, doc.key, r.key, b}
	if writeGuardedRecord(filepath.Join(o.state.path, productClaimName(b.Scope.Document)), c) != nil {
		return nil, ErrProductLocal
	}
	return &ProductDocument{p: p, claim: c}, nil
}

func (d *ProductDocument) state(o productOpen) (doc, receipts *guardedDir, l *ReceiptLedger, err error) {
	var stored productClaim
	if readGuardedRecord(filepath.Join(o.state.path, productClaimName(d.claim.Binding.Scope.Document)), &stored) != nil || stored != d.claim {
		return nil, nil, nil, ErrProductLocal
	}
	defer func() {
		if err != nil {
			if receipts != nil {
				receipts.close()
			}
			if doc != nil {
				doc.close()
			}
		}
	}()
	doc, err = openGuardedDir(filepath.Join(d.p.dir, "HND-State", "doc-"+d.claim.Binding.Scope.Document))
	if err != nil || doc.key != d.claim.DocRootKey {
		return doc, nil, nil, ErrProductLocal
	}
	rPath := filepath.Join(d.p.dir, "HND-State", "doc-"+d.claim.Binding.Scope.Document, "receipts")
	receipts, err = openGuardedDir(rPath)
	if err != nil || receipts.key != d.claim.ReceiptKey {
		return doc, receipts, nil, ErrProductLocal
	}
	l, err = OpenReceiptLedger(rPath, d.claim.Binding, false)
	return
}

func (d *ProductDocument) withState(ctx context.Context, action func(productOpen, *guardedDir, *ReceiptLedger) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	o, e := d.p.lock(false)
	if e != nil {
		return e
	}
	defer o.close()
	doc, receipts, l, e := d.state(o)
	if e != nil {
		return e
	}
	defer doc.close()
	defer receipts.close()
	return action(o, doc, l)
}

func productPending(doc *guardedDir) (intent guardedIntent, err error) {
	err = readGuardedRecord(filepath.Join(doc.path, "pending.json"), &intent)
	return
}

func (d *ProductDocument) Read(ctx context.Context) (local Local, body []byte, err error) {
	err = d.withState(ctx, func(o productOpen, doc *guardedDir, l *ReceiptLedger) error {
		cur, e := l.Current()
		if e != nil {
			return e
		}
		local.Applied = cur.ID
		if _, e = productPending(doc); e == nil {
			local.Pending = true
		} else if !os.IsNotExist(e) {
			return e
		}
		f, _, e := openGuardedFile(filepath.Join(o.work.path, d.claim.Name), false)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		defer f.Close()
		local.Present = true
		local.Content, body, e = guardedSnapshot(ctx, f)
		return e
	})
	return
}

func (d *ProductDocument) CanPublish(job journal.Job) error {
	return d.withState(context.Background(), func(_ productOpen, doc *guardedDir, l *ReceiptLedger) error {
		if _, e := productPending(doc); !os.IsNotExist(e) {
			return ErrProductLocal
		}
		if job.Path != d.claim.Name {
			return ErrProductFilename
		}
		return l.CanPublish(job)
	})
}

func (d *ProductDocument) ConfirmUpload(ctx context.Context, r Revision) error {
	return d.withState(ctx, func(_ productOpen, doc *guardedDir, l *ReceiptLedger) error {
		if _, e := productPending(doc); !os.IsNotExist(e) {
			return ErrProductLocal
		}
		return l.ConfirmUpload(ctx, r)
	})
}

// Check only our own pinned document folders, including abandoned staged
// bytes, before retaining another displaced file. Never prune automatically.
func (p *ProductLocal) reserveRecovery(o productOpen, bytes int64) error {
	if bytes < 0 || bytes > productRecoveryLimit {
		return ErrProductRecoveryFull
	}
	claims, e := p.claims(o)
	if e != nil {
		return e
	}
	for id, c := range claims {
		dir, e := openGuardedDir(filepath.Join(p.dir, "HND-State", "doc-"+id))
		if e != nil || dir.key != c.DocRootKey {
			if dir != nil {
				dir.close()
			}
			return ErrProductLocal
		}
		list, e := os.ReadDir(dir.path)
		dir.close()
		if e != nil || len(list) >= 128 {
			return ErrProductRecoveryFull
		}
		for _, entry := range list {
			n := entry.Name()
			if !strings.HasPrefix(n, "previous-") && !strings.HasPrefix(n, "stage-") {
				continue
			}
			info, e := entry.Info()
			if e != nil || !info.Mode().IsRegular() || info.Size() > MaxProductFileBytes {
				return ErrProductLocal
			}
			bytes += info.Size()
			if bytes > productRecoveryLimit {
				return ErrProductRecoveryFull
			}
		}
	}
	return nil
}

func productCurrent(l *ReceiptLedger) (Revision, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current()
}

var errProductIntent = errors.New("local download intent requires reconciliation before sync")

// OpenRegisteredDocument is for a caller already holding the workspace-wide
// owner lease. It enrolls only an absent exact claim; corrupt state or a
// partial preceding attempt is never reinterpreted as an empty claim.
func (p *ProductLocal) OpenRegisteredDocument(name string, b LedgerBinding) (*ProductDocument, error) {
	if ValidateProductFilename(name) != nil || !validLedgerBinding(b) ||
		b.Scope.Workspace != p.b.Workspace || b.LocalRootKey != p.b.Work {
		return nil, ErrProductLocal
	}
	current, err := p.lock(false)
	if err != nil {
		return nil, err
	}
	claims, err := p.claims(current)
	current.close()
	if err != nil {
		return nil, err
	}
	_, exists := claims[b.Scope.Document]
	return p.OpenDocument(name, b, !exists)
}
