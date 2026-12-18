//go:build windows && amd64

package main

import (
	"errors"
	"testing"
)

func TestPreviewRejectsClientCommands(t *testing.T) {
	for _, args := range [][]string{{"--setup"}, {"--app"}, {"--login-primary"}, {"--worker-my-drive-view", "cfg"}, {"--restore-google-drive"}, {"--self-test", "--setup"}, {"--about", "--app"}, {"X:\\personal.txt"}, {"--workspace-self-test", "C:\\personal"}} {
		fail := func() { t.Fatalf("unexpected dispatch for %q", args) }
		if run(args, func(bool) error { fail(); return nil }, fail, func(bool) error { fail(); return nil }, func() error { fail(); return nil }) != 2 {
			t.Fatalf("accepted %q", args)
		}
	}
}
func TestPreviewLaunchModes(t *testing.T) {
	var calls []bool
	demo := func(ui bool) error { calls = append(calls, ui); return nil }
	about := 0
	show := func() { about++ }
	var workCalls int
	workspace := func() error { workCalls++; return nil }
	var modes []bool
	view := func(v bool) error { modes = append(modes, v); return nil }
	if run(nil, demo, show, view, workspace) != 0 || run([]string{"--google-readonly"}, demo, show, view, workspace) != 0 || len(modes) != 2 || modes[0] || !modes[1] {
		t.Fatal("viewer mode")
	}
	if run([]string{"--sample"}, demo, show, view, workspace) != 0 || run([]string{"--self-test"}, demo, show, view, workspace) != 0 || run([]string{"--about"}, demo, show, view, workspace) != 0 || about != 1 || len(calls) != 2 || !calls[0] || calls[1] {
		t.Fatal("wrong preview mode")
	}
	if run([]string{"--sample"}, func(bool) error { return errors.New("busy") }, show, view, workspace) != 1 {
		t.Fatal("ignored mount failure")
	}

	if run([]string{"--workspace-self-test"}, demo, show, view, workspace) != 0 || workCalls != 1 {
		t.Fatal("workspace check did not dispatch alone")
	}
	if run([]string{"--workspace-self-test"}, demo, show, view, func() error { return errors.New("fixture failed") }) != 1 {
		t.Fatal("workspace check concealed failure")
	}
}
