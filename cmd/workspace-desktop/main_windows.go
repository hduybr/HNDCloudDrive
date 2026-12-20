//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

var Version = "0.1.0-dev.69"
var BuildStamp = "unstamped"
var Author = "Hoàng Ngọc Duy"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "--version":
		fmt.Fprintf(out, "HND CloudDrive %s %s\n", Version, BuildStamp)
		return 0
	case len(args) == 1 && args[0] == "--check-ready":
		ready, err := auth.WorkspaceOAuthReady()
		if err != nil {
			fmt.Fprintln(errOut, "Unable to check workspace configuration.")
			return 1
		}
		if json.NewEncoder(out).Encode(struct {
			Version    string `json:"version"`
			BuildStamp string `json:"build_time"`
			Author     string `json:"author"`
			OAuthReady bool   `json:"oauth_ready"`
		}{Version, BuildStamp, Author, ready}) != nil {
			return 1
		}
		return 0
	case len(args) > 0:
		fmt.Fprintln(errOut, "Unsupported workspace option.")
		return 2
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var letter wincloud.WorkspaceLetter
	defer letter.Close()
	b := desktopBackend(ctx, &letter)

	if err := wincloud.RunWorkspaceUIWithBuild(ctx, b, wincloud.WorkspaceUIBuild{Version: Version, BuildStamp: BuildStamp, Author: Author, OnReady: func() { go func() { _ = b.Run(ctx, 12*time.Second) }() }}); err != nil {
		fmt.Fprintln(errOut, "Unable to open the workspace window.")
		return 1
	}
	return 0
}
