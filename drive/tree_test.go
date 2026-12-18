package drive

import (
	"context"
	"strings"
	"testing"
)

type listTree map[string][]File

func (l listTree) List(_ context.Context, id, page string) ([]File, string, error) {
	return l[id], "", nil
}
func TestPreviewTreeSafeNamesAndDuplicates(t *testing.T) {
	a := fixture("a", "1")
	a.ID = "A"
	a.Name = "report.txt"
	b := fixture("b", "1")
	b.ID = "B"
	b.Name = "REPORT.txt"
	c := fixture("c", "1")
	c.ID = "C"
	c.Name = "CON.txt"
	folder := File{ID: "D", Name: "Tài liệu", MimeType: FolderMime}
	d := fixture("d", "1")
	d.ID = "E"
	d.Name = "Báo cáo.txt"
	plan, e := PlanPreviewTree(context.Background(), listTree{"root": {a, b, c, folder}, "D": {d}}, "root")
	if e != nil || len(plan.Entries) != 5 {
		t.Fatalf("tree: %+v %v", plan, e)
	}
	names := map[string]bool{}
	for _, n := range plan.Entries {
		if len(n.Path) == 1 {
			v := strings.ToLower(n.Path[0])
			if names[v] {
				t.Fatal("duplicate local name")
			}
			names[v] = true
		}
		if n.File.ID == "E" && (len(n.Path) != 2 || n.Path[0] != "Tài liệu" || n.Path[1] != "Báo cáo.txt") {
			t.Fatal("valid Unicode path not preserved")
		}
		if n.File.ID == "A" || n.File.ID == "B" || n.File.ID == "C" {
			if !strings.HasPrefix(n.Path[0], "~hnd-") {
				t.Fatal("unsafe name not escaped")
			}
		}
	}
}
func TestPreviewTreeRejectsRepeatedIdentity(t *testing.T) {
	f := File{ID: "root", Name: "cycle", MimeType: FolderMime}
	if _, e := PlanPreviewTree(context.Background(), listTree{"root": {f}}, "root"); e == nil {
		t.Fatal("cycle accepted")
	}
}
