package main

import "testing"

func TestPlatformGate(t *testing.T) {
	for _, a := range [][]string{{"app"}, {"app", "--setup"}, {"app", "--login-primary"}, {"app", "--worker-my-drive-view", "cfg"}, {"app", "--restore-google-drive"}, {"app", "--version", "extra"}, {"app", "--local-check", "--app"}, {"app", "--local-check-ui", "--setup"}, {"app", "--local-demo", "--login-primary"}, {"app", "--local-demo-test", "--app"}} {
		if diagnosticOrRemoval(a) {
			t.Fatal("unsafe bypass", a)
		}
	}
	for _, a := range []string{"--version", "--about", "--native-check", "--local-check", "--local-check-ui", "--local-demo", "--local-demo-test", "--uninstall-preview"} {
		if !diagnosticOrRemoval([]string{"app", a}) {
			t.Fatal(a)
		}
	}
}
