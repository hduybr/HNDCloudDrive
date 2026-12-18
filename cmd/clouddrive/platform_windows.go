//go:build windows && amd64

package main

func diagnosticOrRemoval(args []string) bool {
	if len(args) != 2 {
		return false
	}
	switch args[1] {
	case "--version", "--native-check", "--about", "--uninstall-preview":
		return true
	}
	return false
}
