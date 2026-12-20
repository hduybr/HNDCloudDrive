//go:build windows

package gdrive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/workspace"
)

func TestNativeProductIndexStateReopensExactAndRejectsRollback(t *testing.T) {
	ctx := context.Background()
	f, src := makeIndexedFixture(t)
	dir := filepath.Join(t.TempDir(), "Index")
	s, e := CreateProductIndexState(dir, f.anchor)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = CreateProductIndexState(dir, f.anchor); !errors.Is(e, ErrProductIndexState) {
		t.Fatal("existing index reset", e)
	}

	f.files["id1"] = f.indexedRecord("Alpha-private-fixture-123.txt", "id1")
	first, e := s.refresh(ctx, src, f)
	if e != nil || len(first) != 1 {
		t.Fatalf("first refresh %d %v", len(first), e)
	}
	blob, e := os.ReadFile(filepath.Join(dir, trialName(1)))
	if e != nil || bytes.Contains(blob, []byte(first[0].Name)) {
		t.Fatal("discovery metadata was not protected", e)
	}
	copy(first, []IndexedDocument{{}})
	unchanged, e := s.refresh(ctx, src, f)
	if e != nil || len(unchanged) != 1 || unchanged[0].Name == "" {
		t.Fatal("shared caller slice escaped or unchanged refresh failed", e)
	}
	if _, e = os.Stat(filepath.Join(dir, trialName(2))); !os.IsNotExist(e) {
		t.Fatal("unchanged listing wrote generation")
	}

	f.files["id2"] = f.indexedRecord("Beta.txt", "id2")
	second, e := s.refresh(ctx, src, f)
	if e != nil || len(second) != 2 {
		t.Fatalf("second refresh %d %v", len(second), e)
	}
	s, e = OpenProductIndexState(dir, f.anchor)
	if e != nil {
		t.Fatal(e)
	}
	loaded, e := s.Load()
	if e != nil || len(loaded) != 2 || loaded[0] != second[0] || loaded[1] != second[1] {
		t.Fatal("restart dropped index pins", e)
	}

	delete(f.files, "id1")
	if got, e := s.refresh(ctx, src, f); got != nil || !errors.Is(e, workspace.ErrIncomplete) {
		t.Fatal("missing old child accepted across restart", e)
	}
	loaded, e = s.Load()
	if e != nil || len(loaded) != 2 {
		t.Fatal("missing remote child deleted local checkpoint", e)
	}
	bad := f.anchor
	bad.PermissionID = "wrong"
	if _, e = OpenProductIndexState(dir, bad); !errors.Is(e, ErrProductIndexState) {
		t.Fatal("state adopted under wrong account", e)
	}
	if f.posts != 0 || f.reserved != 0 {
		t.Fatal("state refresh modified provider")
	}
}

func TestNativeProductIndexStateRefusesUncommittedAndMissingGeneration(t *testing.T) {
	ctx := context.Background()
	for _, failure := range []string{"orphan-generation", "missing-generation", "partial-anchor", "wrong-directory"} {
		t.Run(failure, func(t *testing.T) {
			f, src := makeIndexedFixture(t)
			parent := t.TempDir()
			dir := filepath.Join(parent, "Index")
			s, e := CreateProductIndexState(dir, f.anchor)
			if e != nil {
				t.Fatal(e)
			}
			f.files["id"] = f.indexedRecord("Alpha.txt", "id")
			if _, e = s.refresh(ctx, src, f); e != nil {
				t.Fatal(e)
			}
			switch failure {
			case "orphan-generation":
				if e = os.WriteFile(filepath.Join(dir, trialName(2)), []byte("partial"), 0600); e != nil {
					t.Fatal(e)
				}
			case "missing-generation":
				if e = os.Remove(filepath.Join(dir, trialName(1))); e != nil {
					t.Fatal(e)
				}
			case "partial-anchor":
				if e = os.Truncate(filepath.Join(dir, trialAnchorName), 63); e != nil {
					t.Fatal(e)
				}
			case "wrong-directory":
				copyDir := filepath.Join(parent, "Copy")
				if e = os.Mkdir(copyDir, 0700); e != nil {
					t.Fatal(e)
				}
				for _, n := range []string{trialLockName, trialBindName, trialAnchorName, trialName(1)} {
					b, e := os.ReadFile(filepath.Join(dir, n))
					if e != nil {
						t.Fatal(e)
					}
					if e = os.WriteFile(filepath.Join(copyDir, n), b, 0600); e != nil {
						t.Fatal(e)
					}
				}
				dir = copyDir
			}
			if _, e = OpenProductIndexState(dir, f.anchor); !errors.Is(e, ErrProductIndexState) {
				t.Fatal("unsafe local state accepted", e)
			}
		})
	}
}
