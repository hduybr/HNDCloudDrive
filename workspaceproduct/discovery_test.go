package workspaceproduct

import (
	"context"
	"testing"
	"time"
)

func TestNewNativeNameDwellAndKnownTemporaryEntries(t *testing.T) {
	ctx := context.Background()
	reg := fixtureRegistry{}
	p := newFixturePeer(t, reg, map[string]*fixtureStore{})
	ready, _ := DocumentForName("Report.txt")
	p.edit(ready, "ready")
	// An old registry entry must also be excluded from traffic.
	temporary, _ := DocumentForName("office-save-123.TMP")
	reg[temporary.Key] = temporary
	stamp := FileStamp{Volume: 4, FileID: 5, Size: 5, LastWrite: 6}
	cfg := p.config(1)
	cfg.Scanner = scannerFunc(func(context.Context) (Listing, error) {
		return Listing{RootKey: p.key, Complete: true, Names: []string{ready.Name, "upload.crdownload", "~$office.xlsx"},
			Stamps: map[string]FileStamp{ready.Name: stamp}}, nil
	})
	c, e := New(cfg)
	if e != nil {
		t.Fatal(e)
	}
	opens := p.opens
	if r, e := c.Cycle(ctx); e != nil || r.Deferred != 1 || r.Skipped != 3 || r.Registered != 0 || p.opens != opens {
		t.Fatalf("unsafe first sighting %+v %v", r, e)
	}
	seen := c.observed[ready.Key]
	seen.since = time.Now().Add(-2 * discoveryDwell)
	c.observed[ready.Key] = seen
	stamp.FileID++ // An atomic replacement must restart the dwell.
	if r, e := c.Cycle(ctx); e != nil || r.Deferred != 1 || r.Registered != 0 || p.opens != opens {
		t.Fatalf("stale identity registered %+v %v", r, e)
	}
	seen = c.observed[ready.Key]
	seen.since = time.Now().Add(-2 * discoveryDwell)
	c.observed[ready.Key] = seen
	if r, e := c.Cycle(ctx); e != nil || r.Deferred != 0 || r.Registered != 1 || r.Published != 1 || r.Skipped != 3 || p.opens != opens+1 {
		t.Fatalf("stable discovery not reconciled %+v %v", r, e)
	}
}
