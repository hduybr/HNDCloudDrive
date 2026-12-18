//go:build windows && amd64

package wincloud

import (
	"strings"
	"testing"
)

func TestConflictDisplayDoesNotExposeQueueInternals(t *testing.T) {
	jobs := []queuedProjection{
		{Intent: localProjectionIntent{Relative: "Reports\\One.txt", HoldReason: "conflict", Payload: "payload-secret.snapshot"}},
		{Intent: localProjectionIntent{Relative: "Pending.txt", HoldReason: "deferred"}},
		{Intent: localProjectionIntent{Relative: "Folder\\A\nsecret.txt", HoldReason: "conflict"}},
	}
	got := conflictPathsForDisplay(jobs)
	if !strings.Contains(got, "Reports\\One.txt") || !strings.Contains(got, "Folder\\A?secret.txt") ||
		strings.Contains(got, "payload-secret") || strings.Contains(got, "Pending.txt") || strings.Contains(got, "\nsecret") {
		t.Fatalf("unexpected conflict menu content: %q", got)
	}
}
func TestConflictDisplayBounded(t *testing.T) {
	jobs := make([]queuedProjection, 8)
	for i := range jobs {
		jobs[i].Intent.HoldReason = "conflict"
		jobs[i].Intent.Relative = strings.Repeat("A", 100)
	}
	got := conflictPathsForDisplay(jobs)
	if !strings.Contains(got, "3 mục khác") || strings.Count(got, "•") != 5 || len(got) > 900 {
		t.Fatalf("unbounded conflict menu: %q", got)
	}
}
