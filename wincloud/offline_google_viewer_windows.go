//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// An already verified Google sync root may reopen from its bound local cache
// during transport loss, a deadline, or a *typed* retryable provider HTTP
// error (429/500/502/503/504). Never infer offline authority from HTTP text:
// OAuth denial, account mismatch, conflicts and corrupted state fail closed.
// A cancelled user operation is never treated as offline.
func offlineViewerCandidate(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var network net.Error
	if errors.As(err, &network) {
		return true
	}
	if drive.TemporaryProviderFailure(err) {
		return true
	}
	return strings.Contains(err.Error(), "Drive connection failed: network unavailable")
}

// capturePersonalWhenOffline commits local edits to the existing private C:
// projection queue when Google cannot be reached. A failed authentication or
// changed account binding must not be disguised as a connectivity problem.
// The original network error is returned so the ordinary retry loop remains
// active. In particular, this never calls Google or acknowledges a cloud move.
func capturePersonalWhenOffline(cause error, capture func() (QueueCycleReport, error)) (QueueCycleReport, error) {
	if !offlineViewerCandidate(cause) || capture == nil {
		return QueueCycleReport{}, cause
	}
	stats, e := capture()
	if e != nil {
		return stats, errors.Join(cause, fmt.Errorf("save offline Google changes on C: %w", e))
	}
	return stats, cause
}

type savedViewerCatalog struct {
	account string
	root    string
	desired drive.NamespaceIndex
}

// cachedViewerCatalog never contacts Google, creates a binding or rewrites
// files. It reopens only an existing immutable CFAPI identity whose Google
// account is still bound to the same user's encrypted DPAPI session. A
// fresh/new account must first complete the normal live enrollment.
func cachedViewerCatalog(dir string, store *auth.WindowsStore, expectedAccount string) (savedViewerCatalog, error) {
	out := savedViewerCatalog{}
	ledgerPath := filepath.Join(dir, "applied.json")
	stat, e := os.Lstat(ledgerPath)
	if e != nil {
		return out, e
	}
	if !stat.Mode().IsRegular() || stat.Size() == 0 || stat.Size() > projectionLimit {
		return out, errors.New("offline My Drive ledger is not a verified regular file")
	}
	bytes, e := os.ReadFile(ledgerPath)
	if e != nil {
		return out, e
	}
	var ledger projectionLedger
	if e = json.Unmarshal(bytes, &ledger); e != nil || ledger.Schema != 1 || ledger.LocalRoot == 0 ||
		ledger.Account == "" || ledger.Applied.RootID == "" {
		return out, errors.New("offline My Drive ledger identity invalid")
	}
	if expectedAccount != "" && ledger.Account != expectedAccount {
		return out, errors.New("offline My Drive account identity changed")
	}
	if e = ledger.Applied.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return out, e
	}
	if e = store.VerifyBoundAccount(ledger.Account); e != nil {
		return out, e
	}
	root := filepath.Join(dir, "My Drive (Read Only)")
	actual, e := rootIdentity(root)
	if e != nil || actual != ledger.LocalRoot {
		return out, errors.New("offline My Drive Cloud Files root registration changed")
	}
	desired, e := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), ledger.Account, ledger.Applied.RootID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	return savedViewerCatalog{account: ledger.Account, root: ledger.Applied.RootID, desired: desired}, nil
}
