package gdrive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hnd/clouddrive/workspace"
)

func TestIndexedProductMutationRechecksDuplicateAfterOpen(t *testing.T) {
	ctx := context.Background()
	f, src := makeIndexedFixture(t)
	d, e := prepareIndexedDocument(ctx, src, f.anchor, "Alpha.txt", f)
	if e != nil {
		t.Fatal(e)
	}
	a, e := openIndexedDocument(ctx, src, d, f, true)
	if e != nil {
		t.Fatal(e)
	}
	scope := d.Folder.Document.Scope
	reserved, e := a.Reserve(ctx, scope)
	if e != nil {
		t.Fatal(e)
	}
	r := workspace.Revision{Scope: scope, ID: "fixture-revision", ObjectID: reserved, Content: workspace.Content{SHA256: "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7", Size: 4}}
	if e = a.BindPendingRevision(r); e != nil {
		t.Fatal(e)
	}
	f.files["new-duplicate"] = f.indexedRecord("ALPHA.TXT", "new-duplicate")
	reserveCalls := f.reserved
	if _, e = a.Reserve(ctx, scope); !errors.Is(e, ErrProductIndex) || f.reserved != reserveCalls {
		t.Fatal("duplicate after opening still reserved", e)
	}
	if e = a.Create(ctx, r, strings.NewReader("data")); !errors.Is(e, ErrProductIndex) || f.posts != 1 {
		t.Fatal("duplicate after opening still permitted upload", e)
	}
}
