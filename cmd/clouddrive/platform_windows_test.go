package main

import "testing"

func TestPlatformGate(t *testing.T) {
	for _, a := range [][]string{{"app"}, {"app", "--setup"}, {"app", "--login-primary"}, {"app", "--worker-my-drive-view", "cfg"}, {"app", "--restore-google-drive"}, {"app", "--version", "extra"}} {
		if diagnosticOrRemoval(a) {
			t.Fatal("unsafe bypass", a)
		}
	}
	for _, a := range []string{"--version", "--about", "--native-check", "--uninstall-preview"} {
		if !diagnosticOrRemoval([]string{"app", a}) {
			t.Fatal(a)
		}
	}
}
