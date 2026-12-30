//go:build windows && amd64

package main

import "testing"

func TestFullLaunchMode(t *testing.T) {
	for _, row := range []struct {
		args           []string
		background, ok bool
	}{
		{nil, false, true}, {[]string{"--startup"}, true, true},
		{[]string{"--startup", "--version"}, false, false}, {[]string{"--version"}, false, false}, {[]string{"--explorer-add", "Z:"}, false, false}, {[]string{"--remove-explorer-menus"}, false, false}, {[]string{"unknown"}, false, false},
	} {
		bg, ok := fullLaunchMode(row.args)
		if bg != row.background || ok != row.ok {
			t.Fatalf("%q => hidden=%v,valid=%v", row.args, bg, ok)
		}
	}
}
