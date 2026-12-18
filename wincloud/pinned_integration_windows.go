//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

var setPinState = dll.NewProc("CfSetPinState")

type PinIntegrationReport struct {
	FixtureFolder, LocalRoot                                   string
	PinRequested, Hydrated, OfflineRead, NoCloudEcho, SameRoot bool
	Reconnected                                                bool
	OnlineFetches, RemoteDownloads                             int64
}

// Isolated native pin test: creates only a uniquely named Google test folder
// and one file, retains both for inspection. It never adopts or modifies an
// existing user Drive root or the Build22/AppPreview fixture.
func CheckPinnedIntegration(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out PinIntegrationReport, err error) {
	if err = workerAccount(ctx, c, store); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return
	}
	out.FixtureFolder = scope.Root.Name
	id, err := scope.Reserve(ctx)
	if err != nil {
		return
	}
	const body = "HND CloudDrive pinned offline native fixture\n"
	const name = "Pin-Offline-Fixture.txt"
	_, err = scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: name,
		SHA256: namespaceHash(body), Size: int64(len(body)),
	}, []byte(body))
	if err != nil {
		return
	}
	index, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	target, exists := index.Nodes[id]
	if !exists || target.File.SHA256 != namespaceHash(body) {
		return out, errors.New("new isolated cloud pin fixture missing")
	}
	dir, err := os.MkdirTemp("", "hnd-cloud-pin-")
	if err != nil {
		return
	}
	out.LocalRoot = dir
	p, err := openProjection(dir, account, index, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	rootID := p.state.LocalRoot
	created, err := p.reconcile(index, false)
	if err != nil {
		return
	}
	if created.Created != 1 {
		return out, fmt.Errorf("unexpected pin placeholder projection: %+v", created)
	}
	full, err := projectionPath(p.fs.path, p.state.Applied, id)
	if err != nil {
		return
	}
	before, err := p.inspect(full, target, true)
	if err != nil || !before.partial || before.onDisk != 0 {
		return out, errors.New("pin fixture prehydrated unexpectedly")
	}
	path, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return
	}
	result, _, _ := setPinState.Call(uintptr(h), 1, 0, 0)
	windows.CloseHandle(h)
	if err = hresult("set fixture pin state", result); err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(path)
	if err != nil {
		return
	}
	out.PinRequested = attrs&fileAttributePinned != 0
	if !out.PinRequested {
		return out, errors.New("Windows did not apply requested pin")
	}
	beforeDownloads := p.fs.provider.cache.Stats().Downloads
	w := &unifiedWorker{p: p}
	// The platform may already have dispatched asynchronous hydration when
	// CfSetPinState returned; our bounded foreground cycle is the fallback.
	for i := 0; i < 4; i++ {
		pins, e := w.syncPins(ctx, true)
		if e != nil {
			return out, e
		}
		if pins.Requested == 1 && pins.Ready == 1 && pins.Waiting == 0 {
			out.Hydrated = true
			break
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !out.Hydrated {
		return out, errors.New("pinned content not fully hydrated")
	}
	out.OnlineFetches = p.fs.Fetches()
	out.RemoteDownloads = int64(p.fs.provider.cache.Stats().Downloads - beforeDownloads)
	p.fs.SetOffline(true)
	got, e := os.ReadFile(full)
	if e != nil || string(got) != body {
		return out, errors.Join(e, errors.New("pinned bytes unavailable offline"))
	}
	out.OfflineRead = true
	pins, e := w.syncPins(ctx, false)
	if e != nil || pins.Ready != 1 || pins.Waiting != 0 {
		return out, errors.Join(e, errors.New("offline pin state regressed"))
	}
	out.NoCloudEcho = p.fs.provider.cache.Stats().Downloads == int(beforeDownloads)+int(out.RemoteDownloads)
	// Pin/attribute changes alone must never create an upload intent.
	q, e := p.queue()
	if e != nil {
		return out, e
	}
	staged, e := q.capture()
	if e != nil {
		return out, e
	}
	jobs, e := q.pending()
	if e != nil {
		return out, e
	}
	out.NoCloudEcho = out.NoCloudEcho && staged == 0 && len(jobs) == 0
	if !out.NoCloudEcho {
		return out, errors.New("pin event incorrectly staged a cloud upload")
	}
	// A second provider registration must reuse exactly the existing root,
	// and the pinned file must remain readable without any cloud request.
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	next, e := openProjection(dir, account, index, c, false)
	if e != nil {
		return out, e
	}
	p = next // deferred close now applies to the reconnected provider
	p.fs.SetOffline(true)
	reloaded, e := os.ReadFile(full)
	if e != nil || string(reloaded) != body {
		return out, errors.Join(e, errors.New("pin lost after reconnect"))
	}
	out.Reconnected = true
	if p.fs.provider.cache.Stats().Downloads != 0 {
		return out, errors.New("reconnect unexpectedly downloaded from cloud")
	}
	afterRoot, e := rootIdentity(p.fs.path)
	out.SameRoot = e == nil && afterRoot == rootID
	if !out.NoCloudEcho || !out.SameRoot {
		return out, errors.New("pinned offline safety checks failed")
	}
	return
}
