//go:build windows && amd64

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFullOfflineAmbiguousListing(t *testing.T) {
	for _, tc := range []struct {
		list string
		want error
	}{
		{`[{"Path":"a/x","Size":0},{"Path":"a","IsDir":true}]`, nil},
		{`[{"Path":"a/x","Size":0},{"Path":"A","IsDir":true}]`, errUnsafe},
		{`[{"Path":"A","Size":0},{"Path":"A/x","Size":0}]`, errUnsafe},
		{`[{"Path":"a/x","Size":0},{"Path":"a","Size":0}]`, errUnsafe},
		{`[{"Path":"a/x","Size":0},{"Path":"A/y","Size":0}]`, errUnsafe},
		{`[{"Path":"a","Size":null}]`, errMount},
		{`[{"Path":"a"}]`, errMount},
		{`[{"Path":"a","Size":0}] []`, errMount},
		{`[] garbage`, errMount},
	} {
		if e := planSize(strings.NewReader(tc.list), 0); !errors.Is(e, tc.want) {
			t.Errorf("%s: %v", tc.list, e)
		}
	}
}

func TestFullOfflineDiskReservation(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a.txt")
	if e := os.WriteFile(p, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	fi, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name   string
		size   int
		offset time.Duration
		want   error
	}{
		{"a.txt", 4, 0, nil}, {"b.txt", 4, 0, errDisk}, {"a.txt", 4, time.Second, errDisk}, {"a.txt", 6, 0, errDisk},
	} {
		data := fmt.Sprintf(`[{"Path":%q,"Size":%d,"ModTime":%q}]`, tc.name, tc.size, fi.ModTime().Add(tc.offset).Format(time.RFC3339Nano))
		if e := planCopy(strings.NewReader(data), 0, d); !errors.Is(e, tc.want) {
			t.Errorf("%v: %v", tc, e)
		}
	}
}

func TestFullOfflineManualWriter(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "edit.txt")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	got := checkWriters(d, time.Now(), false)
	if e := f.Close(); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(got, errEditing) {
		t.Fatal("manual sync accepted an open writer")
	}
	if e := checkWriters(d, time.Now(), false); e != nil {
		t.Fatal(e)
	}
}
