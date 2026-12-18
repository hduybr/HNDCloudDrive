//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// watchPersonalRootChanges is the reliable NTFS fallback for Windows Cloud
// Files installations that do not emit FILE_CLOSE_COMPLETION notifications
// for modified placeholders. FindFirstChangeNotification watches the enrolled
// root and subdirectories, without reading files, scanning the tree or making
// any Google API requests. The single-owner writer captures and queues later.
// It is deliberately bounded in time, and cancellation closes the kernel
// notification handle. The normal 12-second poll remains an independent
// fallback if this optional watcher fails or drops an event.
func watchPersonalRootChanges(ctx context.Context, root string, wake chan struct{}, ready chan<- struct{}) error {
	if !filepath.IsAbs(root) || wake == nil {
		return errors.New("personal change watcher requires a bound absolute root and queue")
	}
	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	h, err := windows.FindFirstChangeNotification(root, true, mask)
	if err != nil {
		return err
	}
	defer windows.FindCloseChangeNotification(h)
	if ready != nil {
		close(ready)
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		status, err := windows.WaitForSingleObject(h, 400)
		if err != nil {
			return err
		}
		switch status {
		case uint32(windows.WAIT_TIMEOUT):
			continue
		case windows.WAIT_OBJECT_0:
			// Rearm before notifying the consumer so subsequent updates
			// are tracked even while a C: snapshot is being written.
			if err := windows.FindNextChangeNotification(h); err != nil {
				return err
			}
			notifyPersonalLocalClose(wake)
		default:
			return errors.New("Windows root-change notification wait failed")
		}
	}
}
