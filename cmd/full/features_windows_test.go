//go:build windows && amd64

package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestFullOfflinePlan(t *testing.T) {
	for _, c := range []struct {
		data string
		want error
	}{
		{`[{"Path":"Cấp 1","IsDir":true},{"Path":"Cấp 1/a","Size":4}]`, nil},
		{`[{"Path":"x","Size":2},{"Path":"y","Size":3}]`, errDisk},
		{`[{"Path":"a"},{"Path":"A"}]`, errUnsafe},
		{`[{"Path":"../a"}]`, errUnsafe},
		{`[{"Path":"a/CON.txt"}]`, errUnsafe},
		{`[{"Path":"a."}]`, errUnsafe},
		{`[{"Path":"a:b"}]`, errUnsafe},
		{`[{"Path":"a"}`, errMount},
	} {
		if got := planSize(strings.NewReader(c.data), 4); !errors.Is(got, c.want) {
			t.Fatalf("plan %q: %v", c.data, got)
		}
	}
}
func TestFullPairSafety(t *testing.T) {
	for _, first := range []bool{false, true} {
		args := bisyncArgs("hnd:", "data", "state", "history", first)
		if slices.Contains(args, "--resync") != first || slices.Contains(args, "--force") {
			t.Fatal(args)
		}
		for _, s := range []string{"--max-delete 0", "--conflict-resolve none", "--conflict-loser num", "--backup-dir2 history", "--recover", "--compare size,modtime,checksum"} {
			if !strings.Contains(strings.Join(args, " "), s) {
				t.Fatal(s)
			}
		}
	}
}
func TestFullSharePagination(t *testing.T) {
	out, e := drivePages(func(s string) ([]sharedRoot, string, error) {
		if s == "" {
			return nil, "second", nil
		}
		return []sharedRoot{{"id", "Tổ\n1"}}, "", nil
	})
	if e != nil || len(out) != 1 || out[0].Name != "Tổ 1" {
		t.Fatal(out, e)
	}
	_, e = drivePages(func(string) ([]sharedRoot, string, error) { return nil, "loop", nil })
	if e == nil {
		t.Fatal("repeated page token")
	}
	_, e = drivePages(func(string) ([]sharedRoot, string, error) { return []sharedRoot{{Name: "missing"}}, "", nil })
	if e == nil {
		t.Fatal("empty id treated as shared-with-me")
	}
}

func TestFullOfflineNames(t *testing.T) {
	for _, s := range []string{"CON", "con.TXT", "Nul.tar.gz", "LPT¹.x", "Com9.a", "PrN .dat", "a\\b", "a\x01", "aux", "CONOUT$", "lpt³", "COM²", ".", "..", ""} {
		if !invalidComponent(s) {
			t.Errorf("unsafe name %q", s)
		}
	}
	for _, s := range []string{"content.txt", "COM10", "Auxiliary", "Hồ sơ 1", ".gitignore", "LPT9a", "a.b.c"} {
		if invalidComponent(s) {
			t.Errorf("valid name rejected %q", s)
		}
	}
}

func TestTransferPolicy(t *testing.T) {
	for _, google := range []bool{true, false} {
		args := transferArgs([]string{"bisync"}, google)
		if slices.Contains(args, "--multi-thread-cutoff") != google || (google && !slices.Contains(args, "128Mi")) {
			t.Fatal(args)
		}
		if !slices.Contains(args, "20Mi") || !slices.Contains(args, "32Mi") || slices.Contains(args, "--transfers") {
			t.Fatal(args)
		}
	}
}
