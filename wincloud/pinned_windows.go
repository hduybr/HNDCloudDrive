//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"sort"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

// Explorer's "Always keep on this device" sets FILE_ATTRIBUTE_PINNED.
// Respect native user intent; never mark files pinned or download unrequested
// data. Only exact, clean enrolled placeholders can be fetched.
const fileAttributePinned uint32 = 0x00080000
const pinHydratePerCycle = 1

var hydratePlaceholder = dll.NewProc("CfHydratePlaceholder")

type pinReport struct {
	Requested, Ready, Waiting, Downloaded, Deferred int
}

// Pure selection rule, separated from the native I/O for regression tests.
func shouldHydratePin(attributes uint32, info nativeInfo, size int64, protected bool) bool {
	return attributes&fileAttributePinned != 0 && !protected &&
		!info.directory && !info.dirty && info.partial &&
		size > 0 && size <= projectionMaxBytes && info.size == size &&
		info.stamp != ""
}

func (w *unifiedWorker) hydratePin(ctx context.Context, full string, node drive.NamespaceNode) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	path, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return e
	}
	// Open the placeholder itself, never follow an arbitrary replacement.
	h, e := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|
		windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	info, e := inspectNativeHandle(h, node.File.ID, w.p.state.LocalRoot)
	if e != nil {
		return e
	}
	if node.File.Size == nil {
		return errProjectionDeferred
	}
	var basic windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &basic); e != nil {
		return e
	}
	if !shouldHydratePin(basic.FileAttributes, info, *node.File.Size, w.p.protected[node.File.ID]) ||
		info.stamp != node.File.SHA256 {
		return errProjectionDeferred
	}
	// CF_EOF (-1), synchronous, bounded to one file/cycle; provider callback
	// verifies the exact Google account, object ID, size and content hash.
	result, _, _ := hydratePlaceholder.Call(uintptr(h), 0, ^uintptr(0), 0, 0)
	if e = hresult("hydrate pinned native file", result); e != nil {
		return e
	}
	after, e := inspectNativeHandle(h, node.File.ID, w.p.state.LocalRoot)
	if e != nil || after.dirty || after.partial || after.stamp != node.File.SHA256 ||
		after.size != *node.File.Size || after.onDisk != *node.File.Size {
		return errors.Join(e, errors.New("pinned file is not yet fully available offline"))
	}
	return ctx.Err()
}

func (w *unifiedWorker) recordPins(p pinReport) {
	w.report.PinRequested, w.report.PinReady, w.report.PinWaiting = p.Requested, p.Ready, p.Waiting
	w.report.PinFetched += p.Downloaded
	w.report.PinDeferred = p.Deferred
}

// Observe pins without hydrating the metadata scan. Multiple pins are handled
// one-by-one on subsequent cycles rather than consuming disk/CPU in parallel.
func (w *unifiedWorker) syncPins(ctx context.Context, online bool) (out pinReport, transient error) {
	ids := make([]string, 0, len(w.p.state.Applied.Nodes))
	for id, n := range w.p.state.Applied.Nodes {
		if n.File.MimeType != drive.FolderMime {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if e := ctx.Err(); e != nil {
			return out, e
		}
		n := w.p.state.Applied.Nodes[id]
		full, e := projectionPath(w.p.fs.path, w.p.state.Applied, id)
		if e != nil {
			continue
		}
		path, e := windows.UTF16PtrFromString(full)
		if e != nil {
			continue
		}
		// No reads of user content and no network for this attributes query.
		attrs, e := windows.GetFileAttributes(path)
		if e != nil || attrs&fileAttributePinned == 0 {
			continue
		}
		out.Requested++
		info, e := w.p.inspect(full, n, true)
		if e != nil || n.File.Size == nil || info.dirty || info.directory ||
			info.stamp != n.File.SHA256 {
			out.Waiting++
			out.Deferred++
			continue
		}
		if *n.File.Size == 0 && !w.p.protected[id] {
			// A verified empty cloud file is already available offline;
			// never call hydration with an empty transfer buffer.
			out.Ready++
			continue
		}
		if !info.partial && info.onDisk == *n.File.Size {
			out.Ready++
			continue
		}
		out.Waiting++
		if !online || out.Downloaded >= pinHydratePerCycle ||
			!shouldHydratePin(attrs, info, *n.File.Size, w.p.protected[id]) {
			continue
		}
		if e = w.hydratePin(ctx, full, n); e != nil {
			out.Deferred++
			if !errors.Is(e, errProjectionDeferred) {
				transient = e
			}
			break
		}
		out.Downloaded++
		out.Ready++
		out.Waiting--
	}
	return out, transient
}
