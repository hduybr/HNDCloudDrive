//go:build windows && amd64

package main

import (
	"errors"
	"testing"
)

func TestPreviewRejectsClientCommands(t *testing.T) {
	for _, args := range [][]string{{"--setup"}, {"--app"}, {"--login-primary"}, {"--worker-my-drive-view", "cfg"}, {"--restore-google-drive"}, {"--self-test", "--setup"}, {"--about", "--app"}, {"X:\\personal.txt"}} {
		fail := func() { t.Fatalf("unexpected dispatch for %q", args) }
		if run(args, func(bool) error { fail(); return nil }, fail, func(bool) error { fail(); return nil }) != 2 {
			t.Fatalf("accepted %q", args)
		}
	}
}
func TestPreviewLaunchModes(t *testing.T) {
	var calls []bool
	demo := func(ui bool) error { calls = append(calls, ui); return nil }
	about := 0
	show := func() { about++ }
	var modes []bool
	view := func(v bool) error { modes = append(modes, v); return nil }
	if run(nil, demo, show, view) != 0 || run([]string{"--google-readonly"}, demo, show, view) != 0 || len(modes) != 2 || modes[0] || !modes[1] {
		t.Fatal("viewer mode")
	}
	if run([]string{"--sample"}, demo, show, view) != 0 || run([]string{"--self-test"}, demo, show, view) != 0 || run([]string{"--about"}, demo, show, view) != 0 || about != 1 || len(calls) != 2 || !calls[0] || calls[1] {
		t.Fatal("wrong preview mode")
	}
	if run([]string{"--sample"}, func(bool) error { return errors.New("busy") }, show, view) != 1 {
		t.Fatal("ignored mount failure")
	}
}
