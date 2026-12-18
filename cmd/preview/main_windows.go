//go:build windows && amd64

// The public installer ships only the viewer and local sample. Do not forward
// command lines to the development client, even on supported platforms.
package main

import (
	"os"

	"hnd/clouddrive/wincloud"
)

func run(args []string, demo func(bool) error, about func(), viewer func(bool) error, workspaceCheck func() error) int {
	interactive := true
	switch {
	case len(args) == 0 || (len(args) == 1 && args[0] == "--google-readonly"):
		if viewer(len(args) == 1) != nil {
			return 1
		}
		return 0
	case len(args) == 1 && args[0] == "--sample":
	case len(args) == 1 && args[0] == "--self-test":
		interactive = false
	case len(args) == 1 && args[0] == "--workspace-self-test":
		if workspaceCheck() != nil {
			return 1
		}
		return 0
	case len(args) == 1 && args[0] == "--about":
		about()
		return 0
	default:
		return 2
	}
	if err := demo(interactive); err != nil {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], wincloud.RunLocalDemo, wincloud.ShowPreviewAbout, wincloud.RunViewer, wincloud.RunWorkspaceSelfTest))
}
