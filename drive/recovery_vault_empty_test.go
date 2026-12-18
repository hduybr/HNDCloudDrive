package drive

import (
	"errors"
	"testing"

	"hnd/clouddrive/journal"
)

func TestEmptyGoogleRecoveryFolderPageMustBeComplete(t *testing.T) {
	if err := requireEmptyRecoveryFolder(nil, ""); err != nil {
		t.Fatalf("confirmed empty folder was refused: %v", err)
	}
	for _, tc := range []struct {
		name  string
		nodes []NamespaceNode
		next  string
	}{
		{name: "has-remote-child", nodes: []NamespaceNode{{File: File{ID: "new-child"}}}},
		{name: "incomplete-listing", next: "next-page"},
		{name: "child-and-page", nodes: []NamespaceNode{{File: File{ID: "file"}}}, next: "next-page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := requireEmptyRecoveryFolder(tc.nodes, tc.next); !errors.Is(err, journal.ErrConflict) {
				t.Fatalf("nonempty or incomplete Google listing did not hold vault transfer: %v", err)
			}
		})
	}
}
