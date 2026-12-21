//go:build windows && amd64

package previewupdate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateStaging(t *testing.T) {
	base := t.TempDir()
	o, s := fixture("0.1.0-dev.97")
	if p, e := o.Stage(context.Background(), o.Version); p != nil || e == nil {
		t.Fatal("offered current version")
	}
	if p, e := o.stage(context.Background(), fakeClient(t, o, s, "X"+payload[1:]), base); p != nil || e == nil {
		t.Fatal("accepted modified bytes")
	}
	if entries, e := os.ReadDir(base); e != nil || len(entries) > 0 {
		t.Fatal("failed stage not cleaned")
	}
	p, e := o.stage(context.Background(), fakeClient(t, o, s, payload), base)
	if e != nil {
		t.Fatal("valid stage failed")
	}
	defer p.Discard()
	path := p.file.Name()
	if data, e := os.ReadFile(path + ":Zone.Identifier"); e != nil || !strings.Contains(string(data), "ZoneId=3") {
		t.Fatal("missing Internet mark")
	}
	if f, e := os.OpenFile(path, os.O_WRONLY, 0); e == nil {
		f.Close()
		t.Fatal("write possible")
	}
	if os.Remove(path) == nil {
		t.Fatal("delete possible")
	}
	p.Discard()
	if _, e := os.Stat(filepath.Dir(path)); !os.IsNotExist(e) {
		t.Fatal("stage directory remained")
	}
	if p.Launch() == nil {
		t.Fatal("discarded package runnable")
	}
}
