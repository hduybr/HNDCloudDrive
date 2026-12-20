//go:build windows

package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const productTestID = "production"
const productTestDoc = "sheet"
const productTestName = "Annual Report.xlsx"

func newProductTest(t *testing.T) (*ProductLocal, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "HND Workspace")
	p, e := CreateProductLocal(path, productTestID)
	if e != nil {
		t.Fatal(e)
	}
	return p, path
}

func productTestBinding(p *ProductLocal, id string) LedgerBinding {
	return LedgerBinding{Scope: Scope{productTestID, id}, AccountKey: strings.Repeat("a", 64), FolderID: "folder_" + id, LocalRootKey: p.LocalRootKey()}
}

func productOpenTest(t *testing.T, p *ProductLocal, name, id string, init bool) *ProductDocument {
	t.Helper()
	d, e := p.OpenDocument(name, productTestBinding(p, id), init)
	if e != nil {
		t.Fatal(e)
	}
	return d
}

func productPullTest(doc, to, from, before, after string) Decision {
	d := Decision{Action: Pull, Head: Revision{Scope: Scope{productTestID, doc}, ID: to, ObjectID: "obj_" + to, Parent: from, Content: bytesOf(after)}, ExpectedApplied: from, RequireAbsent: from == ""}
	if from != "" {
		d.Expected = bytesOf(before)
	}
	return d
}

func assertProductDoc(t *testing.T, d *ProductDocument, applied, expected string, pending bool) {
	t.Helper()
	l, b, e := d.Read(context.Background())
	if e != nil || l.Applied != applied || !l.Present || l.Pending != pending || string(b) != expected {
		t.Fatalf("wrong product receipt or file: %+v %q; %v", l, b, e)
	}
}

func TestProductLocalMultifileIndependentClaimsAndEdits(t *testing.T) {
	p, path := newProductTest(t)
	a := productOpenTest(t, p, productTestName, productTestDoc, true)
	b := productOpenTest(t, p, "Student Notes.txt", "notes", true)
	ctx := context.Background()
	for _, tc := range []struct {
		d         *ProductDocument
		doc, body string
	}{{a, productTestDoc, "rows"}, {b, "notes", "note"}} {
		if e := tc.d.Apply(ctx, productPullTest(tc.doc, "first", "", "", tc.body), strings.NewReader(tc.body)); e != nil {
			t.Fatal(e)
		}
	}
	p, e := OpenProductLocal(path, productTestID)
	if e != nil {
		t.Fatal(e)
	}
	a = productOpenTest(t, p, productTestName, productTestDoc, false)
	b = productOpenTest(t, p, "Student Notes.txt", "notes", false)
	assertProductDoc(t, a, "first", "rows", false)
	assertProductDoc(t, b, "first", "note", false)
	// Simulate Office-style save (new inode at the same name).
	temp := filepath.Join(p.WorkDir(), "Editor Temp.txt")
	if e = os.WriteFile(temp, []byte("edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(temp, filepath.Join(p.WorkDir(), productTestName)); e != nil {
		t.Fatal(e)
	}
	if e = a.Apply(ctx, productPullTest(productTestDoc, "second", "first", "rows", "next"), strings.NewReader("next")); e == nil {
		t.Fatal("incoming pull replaced newer editor bytes")
	}
	assertProductDoc(t, a, "first", "edit", false)
	if e = b.Apply(ctx, productPullTest("notes", "second", "first", "note", "next"), strings.NewReader("next")); e != nil {
		t.Fatal(e)
	}
	assertProductDoc(t, b, "second", "next", false)
	guardedBytes(t, filepath.Join(path, "HND-State", "doc-notes", "previous-second.bak"), "note")
}

func TestProductLocalRejectsUnsafeNamesWrongScopeAndExistingWorkspace(t *testing.T) {
	p, path := newProductTest(t)
	unsafe := []string{"CON", "COM1.txt", "LPT0.foo", "AUX   .doc", "NUL  .pdf", ".hidden", "x:y", "..\\path.txt", "a/next.txt", "a.", "name ", "A~1.xlsx", "Du\u0303 lieu.csv", strings.Repeat("a", 101)}
	for _, n := range unsafe {
		if !errors.Is(ValidateProductFilename(n), ErrProductFilename) {
			t.Fatalf("unsafe or unsupported name %q accepted", n)
		}
	}
	if _, e := CreateProductLocal(path, productTestID); e == nil {
		t.Fatal("adopted an existing workspace")
	}
	if _, e := OpenProductLocal(path, "wrong"); e == nil {
		t.Fatal("reopened with another workspace key")
	}
	_ = productOpenTest(t, p, productTestName, productTestDoc, true)
	if _, e := p.OpenDocument(strings.ToLower(productTestName), productTestBinding(p, "different"), true); e == nil {
		t.Fatal("case-fold alias claimed")
	}
	if _, e := p.OpenDocument("Different Name.txt", productTestBinding(p, strings.ToUpper(productTestDoc)), true); e == nil {
		t.Fatal("document-ID alias claimed")
	}
	wrong := productTestBinding(p, productTestDoc)
	wrong.AccountKey = strings.Repeat("f", 64)
	if _, e := p.OpenDocument(productTestName, wrong, false); e == nil {
		t.Fatal("reopened with another account key")
	}
}

func TestProductLocalProofReopensAfterAbruptProcessExit(t *testing.T) {
	const childDir = "HND_TEST_PRODUCT_APPLY_DIR"
	if path := os.Getenv(childDir); path != "" {
		p, e := OpenProductLocal(path, productTestID)
		if e != nil {
			t.Fatal(e)
		}
		d := productOpenTest(t, p, productTestName, productTestDoc, false)
		d.stop = func(at string) error {
			if at == "displaced" {
				os.Exit(83)
			}
			return nil
		}
		if e = d.Apply(context.Background(), productPullTest(productTestDoc, "second", "first", "base", "next"), strings.NewReader("next")); e != nil {
			t.Fatal(e)
		}
		t.Fatal("process interruption not reached")
	}
	p, path := newProductTest(t)
	d := productOpenTest(t, p, productTestName, productTestDoc, true)
	if e := d.Apply(context.Background(), productPullTest(productTestDoc, "first", "", "", "base"), strings.NewReader("base")); e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestProductLocalProofReopensAfterAbruptProcessExit$")
	cmd.Env = append(os.Environ(), childDir+"="+path)
	out, e := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 83 {
		t.Fatalf("unexpected child result %v: %s", e, out)
	}
	p, e = OpenProductLocal(path, productTestID)
	if e != nil {
		t.Fatal(e)
	}
	d = productOpenTest(t, p, productTestName, productTestDoc, false)
	state, _, e := d.Read(context.Background())
	if e != nil || state.Present || !state.Pending || state.Applied != "first" {
		t.Fatalf("no interrupted local download: %+v, %v", state, e)
	}
	if e = d.Resume(context.Background()); e != nil {
		t.Fatal(e)
	}
	assertProductDoc(t, d, "second", "next", false)
	guardedBytes(t, filepath.Join(path, "HND-State", "doc-sheet", "previous-second.bak"), "base")
}

func TestProductLocalMissingClaimCannotBeAdopted(t *testing.T) {
	p, path := newProductTest(t)
	d := productOpenTest(t, p, productTestName, productTestDoc, true)
	if e := d.Apply(context.Background(), productPullTest(productTestDoc, "first", "", "", "base"), strings.NewReader("base")); e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(path, "HND-State", productClaimName(productTestDoc))
	if e := os.Remove(marker); e != nil {
		t.Fatal(e)
	}
	if _, e := p.OpenDocument(productTestName, productTestBinding(p, "new_scope"), true); e == nil {
		t.Fatal("missing claim released occupied name")
	}
	if _, e := OpenProductLocal(path, productTestID); e == nil {
		t.Fatal("workspace reopened over missing claim")
	}
	guardedBytes(t, filepath.Join(p.WorkDir(), productTestName), "base")
}

func TestProductLocalPreservesRacedWriteAndUnmanagedFile(t *testing.T) {
	p, path := newProductTest(t)
	d := productOpenTest(t, p, productTestName, productTestDoc, true)
	ctx := context.Background()
	target := filepath.Join(p.WorkDir(), productTestName)
	if e := os.WriteFile(target, []byte("base"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := d.Apply(ctx, productPullTest(productTestDoc, "first", "", "", "base"), strings.NewReader("base")); e == nil {
		t.Fatal("unmanaged target accepted for a pull")
	}
	assertProductDoc(t, d, "", "base", false)
	if e := os.Remove(target); e != nil {
		t.Fatal(e)
	}
	if e := d.Apply(ctx, productPullTest(productTestDoc, "first", "", "", "base"), strings.NewReader("base")); e != nil {
		t.Fatal(e)
	}
	d.stop = func(at string) error {
		if at == "displaced" {
			return os.WriteFile(target, []byte("next"), 0600)
		}
		return nil
	}
	if e := d.Apply(ctx, productPullTest(productTestDoc, "second", "first", "base", "next"), strings.NewReader("next")); e == nil {
		t.Fatal("raced writer overwritten")
	}
	if e := d.Resume(ctx); e == nil {
		t.Fatal("foreign inode accepted on resume")
	}
	assertProductDoc(t, d, "first", "next", true)
	guardedBytes(t, filepath.Join(path, "HND-State", "doc-sheet", "previous-second.bak"), "base")
}
