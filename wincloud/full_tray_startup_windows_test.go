//go:build windows && amd64

package wincloud

import (
	"os"
	"strings"
	"testing"
)

func TestFullStartupVisibilityAndAccountStart(t *testing.T) {
	for _, row := range []struct {
		background, tray bool
		show             uintptr
		calls            int
	}{{true, true, fullHide, 0}, {true, false, fullMinNoActivate, 1}, {false, true, fullShow, 1}, {false, false, fullShow, 1}} {
		trayCalls, showCalls, startCalls := 0, 0, 0
		startFullWindow(row.background, func(hidden bool) bool {
			trayCalls++
			if hidden != row.background {
				t.Fatal("wrong presentation policy")
			}
			return row.tray
		}, func(mode uintptr) {
			showCalls++
			if mode != row.show {
				t.Fatal("unexpected window mode", mode)
			}
		}, func(id int) {
			startCalls++
			if id != 1 || trayCalls != 1 {
				t.Fatal("startup lost account start")
			}
		})
		if trayCalls != 1 || showCalls != row.calls || startCalls != 1 {
			t.Fatal("startup ordering/call count", row)
		}
	}
}
func TestFullStartupDuplicateDoesNotActivate(t *testing.T) {
	calls := 0
	restoreExistingFull(true, func() { calls++ })
	if calls != 0 {
		t.Fatal("background duplicate activated foreground")
	}
	restoreExistingFull(false, func() { calls++ })
	if calls != 1 {
		t.Fatal("manual launch did not restore instance")
	}
}
func TestFullStartupFirstExplicitRevealOverridesMinimized(t *testing.T) {
	for _, firstMinimized := range []bool{false, true} {
		shows, focused := 0, 0
		revealFull(func(mode uintptr) {
			if mode != fullRestore {
				t.Fatal("not a normal restore")
			}
			shows++
		}, func() bool { return firstMinimized && shows == 1 }, func() { focused++ })
		expected := 1
		if firstMinimized {
			expected = 2
		}
		if shows != expected || focused != 1 {
			t.Fatal("first inherited minimized state did not restore")
		}
	}
}
func TestFullStartupShortcutExplicitOnly(t *testing.T) {
	raw, e := os.ReadFile("../packaging/full.iss")
	if e != nil {
		t.Fatal(e)
	}
	var iconCount int
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "Name: ") || !strings.Contains(line, "HNDCloudDrive-Full.exe") {
			continue
		}
		if strings.Contains(line, `{userstartup}\HND CloudDrive Full`) {
			iconCount++
			if !strings.Contains(line, `Parameters: "--startup"`) || !strings.Contains(line, "Tasks: startup") || !strings.Contains(line, "Check: CanWriteStartupShortcut") {
				t.Fatal("startup icon missing scoped background argument")
			}
		} else if strings.Contains(line, "--startup") {
			t.Fatal("manual shortcut accidentally hidden")
		}
	}
	if iconCount != 1 || !strings.Contains(string(raw), "Flags: unchecked") || !strings.Contains(string(raw), "UsePreviousTasks=no") {
		t.Fatal("duplicate or forced startup")
	}
}
