//go:build windows && amd64

package wincloud

import (
	"testing"
	"time"
)

func TestRefreshDueWhenWorkerFinishes(t *testing.T) {
	now := time.Now()
	later := now.Add(3 * time.Second)
	var v FullView
	if v.refreshDue(later, now) {
		t.Fatal("idle window should not spin")
	}
	done := make(chan struct{})
	v.Refresh = done
	if v.refreshDue(later, now) || !v.refreshDue(now, later) {
		t.Fatal("ordinary polling must continue")
	}
	close(done)
	if !v.refreshDue(later, now) {
		t.Fatal("completion was delayed until the normal poll")
	}
}
