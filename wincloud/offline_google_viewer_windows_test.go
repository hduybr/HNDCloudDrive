//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"hnd/clouddrive/drive"
)

func TestCapturePersonalWhenOfflineSavesAndReturnsTransportFailure(t *testing.T) {
	calls := 0
	got, err := capturePersonalWhenOffline(context.DeadlineExceeded, func() (QueueCycleReport, error) {
		calls++
		return QueueCycleReport{Captured: 2, Pending: 3, Conflicts: 1}, nil
	})
	if calls != 1 || got.Captured != 2 || got.Pending != 3 || got.Conflicts != 1 {
		t.Fatalf("offline snapshot was not captured once: calls=%d report=%+v", calls, got)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("offline retry reason lost: %v", err)
	}
}

func TestCapturePersonalWhenOfflineNeverCapturesOnAuthorizationError(t *testing.T) {
	failure := errors.New("Google account does not match saved session")
	called := false
	got, err := capturePersonalWhenOffline(failure, func() (QueueCycleReport, error) {
		called = true
		return QueueCycleReport{Captured: 5}, nil
	})
	if called || got.Captured != 0 || !errors.Is(err, failure) {
		t.Fatalf("auth or identity error was misclassified as offline: called=%v report=%+v err=%v", called, got, err)
	}
}

// A transient Google outage is not an authentication failure. Local C:
// snapshots are still allowed, but the actual cloud request must still fail.
func TestCapturePersonalDuringVerifiedGoogleServerOutage(t *testing.T) {
	for _, status := range []int{408, 429, 500, 502, 503, 504} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			remote := &drive.HTTPStatusError{Status: status, Detail: fmt.Sprintf("Drive request failed (HTTP %d)", status)}
			called := 0
			report, err := capturePersonalWhenOffline(fmt.Errorf("Z account enrollment: %w", remote), func() (QueueCycleReport, error) {
				called++
				return QueueCycleReport{Captured: 1, Pending: 1}, nil
			})
			if called != 1 || report.Captured != 1 || !errors.As(err, &remote) {
				t.Fatalf("failed to save queued local edit while Google is unavailable: called=%d report=%+v err=%v", called, report, err)
			}
		})
	}
}

func TestGoogleProviderRefusalsNeverGrantOfflineCapture(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 409, 412, 422, 501} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			failure := &drive.HTTPStatusError{Status: status, Detail: fmt.Sprintf("HTTP %d", status)}
			called := 0
			if _, err := capturePersonalWhenOffline(failure, func() (QueueCycleReport, error) {
				called++
				return QueueCycleReport{Captured: 1}, nil
			}); called != 0 || !errors.Is(err, failure) {
				t.Fatalf("wrongly treated Google refusal/conflict as transient status=%d err=%v", status, err)
			}
		})
	}
	// Unstructured messages cannot be used to forge provider state.
	if offlineViewerCandidate(errors.New("Drive request failed (HTTP 503)")) {
		t.Fatal("untyped HTTP error was trusted as a verified provider outage")
	}
	if offlineViewerCandidate(errors.Join(context.Canceled,
		&drive.HTTPStatusError{Status: 503, Detail: "HTTP 503"})) {
		t.Fatal("cancelled user request was treated as offline permission")
	}
}

// End-to-end native Windows Cloud Files regression: a real modified
// isolated placeholder must survive a simulated Google 503 in the on-disk
// C: queue. Never calls real Google and never mutates a user file.
func TestGoogle503PreservesActualEditedPlaceholderInDurableCQueue(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	original := p.state.Applied.Nodes["safe-isolated-file"]
	p.source.mu.Lock()
	p.source.source = verifiedBytes{meta: original.File, data: []byte("generated isolated Cloud Files fixture")}
	p.source.mu.Unlock()
	edited := bytes.Repeat([]byte("Q"), int(*original.File.Size))
	if err := os.WriteFile(full, edited, 0600); err != nil {
		t.Fatalf("cannot modify test-only Cloud Files placeholder: %v", err)
	}
	queue, err := p.queue()
	if err != nil {
		t.Fatal(err)
	}
	writer := &personalWriter{p: p, q: queue}
	remote := &drive.HTTPStatusError{Status: 503, Detail: "Drive request failed (HTTP 503)"}
	report, err := capturePersonalWhenOffline(remote, func() (QueueCycleReport, error) {
		return writer.SyncOneCycle(context.Background(), p.state.Applied, false)
	})
	if !errors.Is(err, remote) || report.Captured != 1 || report.Pending != 1 {
		t.Fatalf("Google 503 lost local content queue: report=%+v err=%v", report, err)
	}
	reopened := &projectionQueue{p: p, dir: queue.dir}
	jobs, err := reopened.pending()
	if err != nil || len(jobs) != 1 || !bytes.Equal(jobs[0].Intent.Data, edited) {
		t.Fatalf("durable C: queued bytes differ from local edited file: count=%d err=%v", len(jobs), err)
	}
	got, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(got, edited) {
		t.Fatalf("Google 503 altered or deleted locally edited bytes: %v", err)
	}
}

func TestCapturePersonalWhenOfflineRetainsLocalAndNetworkErrors(t *testing.T) {
	localFailure := errors.New("C: disk cannot persist snapshot")
	got, err := capturePersonalWhenOffline(context.DeadlineExceeded, func() (QueueCycleReport, error) {
		return QueueCycleReport{Captured: 1}, localFailure
	})
	if got.Captured != 1 || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, localFailure) {
		t.Fatalf("offline durable queue failure not preserved: report=%+v err=%v", got, err)
	}
}
