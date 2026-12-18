//go:build windows && amd64

package wincloud

import (
	"context"
	"strings"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type MyDriveInventory struct {
	Folders, BinaryFiles, EmptyFiles, GoogleNative, Unsupported, Total int
	TimeMillis                                                         int64
	AccountVerified, CatalogVerified, ReadOnly                         bool
}

// Only reads the authenticated account's actual "My Drive" metadata.
// No cloud writes, no local mount, no saved filenames or file contents.
// Does not substitute a synthetic fixture for the user's Drive catalog.
func InspectMyDrive(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out MyDriveInventory, err error) {
	started := time.Now()
	defer func() { out.TimeMillis = time.Since(started).Milliseconds() }()
	if err = workerAccount(ctx, c, store); err != nil {
		return
	}
	out.AccountVerified = true
	actualRoot, err := c.MyDriveRoot(ctx)
	if err != nil {
		return
	}
	limits := drive.DefaultNamespaceLimits()
	index, err := drive.BootstrapNamespace(ctx, c, actualRoot, limits)
	if err != nil {
		return
	}
	if err = index.Validate(limits); err != nil {
		return
	}
	for _, n := range index.Nodes {
		out.Total++
		if n.File.MimeType == drive.FolderMime {
			out.Folders++
			continue
		}
		if strings.HasPrefix(n.File.MimeType, "application/vnd.google-apps.") {
			out.GoogleNative++
			continue
		}
		if eligibleProjection(n) {
			out.BinaryFiles++
			if n.File.Size != nil && *n.File.Size == 0 {
				out.EmptyFiles++
			}
		} else {
			out.Unsupported++
		}
	}
	out.ReadOnly = true
	out.CatalogVerified = true
	return
}
