package gdrive

import (
	"context"
	"errors"
	"testing"

	"hnd/clouddrive/workspace"
)

func TestIndexedProductAckedFolderNotVisibleNeverReposts(t *testing.T) {
	ctx := context.Background()
	f, src := makeIndexedFixture(t)
	d, e := prepareIndexedDocument(ctx, src, f.anchor, "Ready.txt", f)
	if e != nil {
		t.Fatal(e)
	}
	f.pages = map[string]indexFixturePage{"": {}}
	for i := 0; i < 2; i++ {
		if _, e = openIndexedDocument(ctx, src, d, f, true); !errors.Is(e, workspace.ErrIncomplete) || f.posts != 1 || f.reserved != 1 {
			t.Fatal("stale list acknowledged or repeated create", e)
		}
	}
	f.pages = nil
	if _, e = openIndexedDocument(ctx, src, d, f, false); e != nil || f.posts != 1 {
		t.Fatal("same exact id failed when visible", e)
	}
}
