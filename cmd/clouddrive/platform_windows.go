//go:build windows && amd64

package main

func diagnosticOrRemoval(args []string) bool {
	if len(args) != 2 {
		return false
	}
	switch args[1] {
	case "--version", "--native-check", "--local-check", "--local-check-ui", "--local-demo", "--local-demo-test", "--about", "--uninstall-preview":
		return true
	}
	return false
}
