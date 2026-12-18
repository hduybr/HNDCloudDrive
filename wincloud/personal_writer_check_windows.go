//go:build windows && amd64

package wincloud

import (
	"context"
	"os"
	"path/filepath"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type PersonalWriterCheck struct {
	AccountBound, MyDriveRootVerified, JournalReadable, NoCloudMutation bool
	IndexedFiles, OutstandingLocalJobs, DurableReservations             int
}

// CheckPersonalWriterScope checks the REAL existing Google account/root with
// read-only API calls before enabling two-way Z:. It never creates a remote
// file or folder and never touches existing local user data.
func CheckPersonalWriterScope(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalWriterCheck, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, e := c.AccountID(ctx)
	if e != nil {
		return out, e
	}
	state, e := AppStateDir()
	if e != nil {
		return out, e
	}
	dir := filepath.Join(filepath.Dir(state), "MyDriveReadOnly")
	catalog, e := cachedViewerCatalog(dir, s, "")
	if e != nil {
		return out, e
	}
	if catalog.account != account {
		return out, os.ErrPermission
	}
	idx, e := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), account, catalog.root, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	reservations, e := loadPersonalWriter(dir, s, account, idx.RootID)
	if e != nil {
		return out, e
	}
	scope, e := drive.NewPersonalMutationScope(ctx, c, account, idx, reservations)
	if e != nil {
		return out, e
	}
	if e = scope.Verify(ctx); e != nil {
		return out, e
	}
	out.AccountBound = true
	out.MyDriveRootVerified = true
	out.JournalReadable = true
	out.NoCloudMutation = true
	out.IndexedFiles = len(idx.Nodes)
	out.DurableReservations = len(reservations)
	// Only count metadata here; the active personal viewer owns the
	// local-queue private directory and may be running concurrently.
	entries, e := os.ReadDir(filepath.Join(dir, "local-queue"))
	if e == nil {
		for _, entry := range entries {
			if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
				out.OutstandingLocalJobs++
			}
		}
	} else if !os.IsNotExist(e) {
		return out, e
	}
	return out, nil
}
