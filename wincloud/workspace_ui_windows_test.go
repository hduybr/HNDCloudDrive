//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWorkspaceUIViewRequiresVerifiedEvidence(t *testing.T) {
	good := WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline, Verified: true}
	for _, tc := range []struct {
		name    string
		model   workspaceUIModel
		english string
	}{
		{"unavailable", workspaceUIModel{}, "Couldn't check"},
		{"disabled", workspaceUIModel{hasStatus: true}, "Off."},
		{"ready but not proven", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline}), "not yet verified"},
		{"offline even with old proof", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOffline, Verified: true}), "Offline."},
		{"offline pending", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOffline, Verified: true, Pending: 1}), "Offline. Changes are waiting"},
		{"pending", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline, Verified: true, Pending: 1}), "waiting to sync"},
		{"conflict", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline, Verified: true, Conflicts: 1}), "conflicting edits"},
		{"need sign-in", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline, Verified: true, NeedsSignIn: true}), "Sign in again"},
		{"in progress", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline, Verified: true, InProgress: true}), "Syncing."},
		{"stale after failure", workspaceUIModel{hasStatus: true, status: good, failure: true}, "Couldn't verify"},
		{"still authorizing", workspaceUIModel{hasStatus: true, status: good, busy: true, action: wuEnable}, "Setting up"},
		{"unknown connectivity", haveWUI(WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIUnknown, Verified: true}), "not yet verified"},
		{"verified", haveWUI(good), "Two-way sync verified."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			en := tc.model.view(previewEnglish)
			vi := tc.model.view(previewVietnamese)
			if !strings.Contains(en.status, tc.english) || vi.status == "" || vi.status == en.status {
				t.Fatalf("unexpected statements en=%q vi=%q", en.status, vi.status)
			}
			if (vi.status == "Đã xác minh đồng bộ hai chiều.") != (tc.name == "verified") {
				t.Fatalf("incorrect verification statement: %q", vi.status)
			}
		})
	}
}

func haveWUI(s WorkspaceUIStatus) workspaceUIModel {
	return workspaceUIModel{hasStatus: true, status: s}
}

type mockWorkspaceUI struct {
	status      WorkspaceUIStatus
	enableCalls int
	syncCalls   int
	openCalls   int
	failEnable  bool
}

func (m *mockWorkspaceUI) Status(context.Context) (WorkspaceUIStatus, error) { return m.status, nil }
func (m *mockWorkspaceUI) Enable(context.Context) error {
	m.enableCalls++
	if m.failEnable {
		return errors.New("mock private backend value")
	}
	m.status = WorkspaceUIStatus{Configured: true, FolderReady: true, Connectivity: WorkspaceUIOnline}
	return nil
}
func (m *mockWorkspaceUI) Sync(context.Context) error {
	m.syncCalls++
	m.status.Verified = true
	return nil
}
func (m *mockWorkspaceUI) OpenFolder(context.Context) error {
	m.openCalls++
	return nil
}

func TestWorkspaceUINativeHiddenControlsAndExplicitOptIn(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	h := wuCreateWindow("STATIC", "", 0x80000000, 0, 0, 640, 280, 0, 0, instance)
	if h == 0 {
		t.Fatal("create hidden native parent")
	}
	defer trayUser.NewProc("DestroyWindow").Call(h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := &mockWorkspaceUI{failEnable: true}
	a := &workspaceUIWindow{ctx: ctx, cancel: cancel, h: h, backend: backend, lang: previewVietnamese, controls: make(map[int]uintptr), result: make(chan workspaceUIResult, 1)}
	if err := a.createControls(instance); err != nil {
		t.Fatal(err)
	}
	if visible, _, _ := trayUser.NewProc("IsWindowVisible").Call(h); visible != 0 {
		t.Fatal("test window must not be visible")
	}
	finish := func() {
		t.Helper()
		select {
		case r := <-a.result:
			a.result <- r
			a.tick()
		case <-time.After(4 * time.Second):
			t.Fatal("mock operation did not finish")
		}
	}
	stringAt := func(id int) string {
		buf := make([]uint16, 300)
		trayUser.NewProc("GetWindowTextW").Call(a.controls[id], uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return windows.UTF16ToString(buf)
	}
	enabled := func(id int) bool {
		n, _, _ := trayUser.NewProc("IsWindowEnabled").Call(a.controls[id])
		return n != 0
	}
	a.start(wuRefresh)
	finish()
	if backend.enableCalls != 0 || enabled(wuOpenID) || !enabled(wuEnableID) || !strings.Contains(stringAt(wuStatusID), "Chưa bật.") {
		t.Fatal("opening workspace implicitly enabled it or had wrong controls")
	}
	a.command(wuOpenID)
	a.command(wuSyncID)
	if a.model.busy {
		t.Fatal("a disabled control dispatched work")
	}
	a.command(wuEnableID)
	finish()
	if backend.enableCalls != 1 || !strings.Contains(stringAt(wuStatusID), "Chưa xác minh được") || strings.Contains(stringAt(wuStatusID), "private") {
		t.Fatal("denied opt-in misreported status or leaked backend error")
	}
	backend.failEnable = false
	a.command(wuEnableID)
	finish()
	if backend.enableCalls != 2 || !enabled(wuOpenID) || !strings.Contains(stringAt(wuStatusID), "Chưa xác minh") {
		t.Fatal("authorization alone reported sync or failed to enable folder opening")
	}
	a.command(wuOpenID)
	finish()
	a.command(wuSyncID)
	finish()
	if backend.openCalls != 1 || backend.syncCalls != 1 || stringAt(wuStatusID) != "Đã xác minh đồng bộ hai chiều." {
		t.Fatal("verified mock round did not reach native status")
	}
}

func TestWorkspaceUIRejectsUnavailableBackendOrCancelledContext(t *testing.T) {
	if RunWorkspaceUI(context.Background(), nil) == nil {
		t.Fatal("a packaged but unwired surface must fail closed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RunWorkspaceUI(ctx, &mockWorkspaceUI{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled launch: %v", err)
	}
}
