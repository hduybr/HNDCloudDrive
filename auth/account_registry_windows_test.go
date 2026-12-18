//go:build windows

package auth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDPAPIAccountRegistryExactIdentityAndTamperRefusal(t *testing.T) {
	r := &WindowsAccountRegistry{path: filepath.Join(t.TempDir(), "index.dpapi"), clientID: "client.apps.googleusercontent.com"}
	initial, e := r.List()
	if e != nil || len(initial) != 0 {
		t.Fatalf("fresh registry not empty: %v", e)
	}
	first := GoogleAccount{ID: "Google-ID-001", Email: "one@example.com"}
	second := GoogleAccount{ID: "Google-ID-002", Email: "two@example.com"}
	if e = r.Add(first); e != nil {
		t.Fatal(e)
	}
	if e = r.Add(second); e != nil {
		t.Fatal(e)
	}
	if e = r.Add(first); !errors.Is(e, ErrAccountExists) {
		t.Fatalf("duplicate registered twice: %v", e)
	}
	got, e := r.List()
	if e != nil || len(got) != 2 || got[0] != first || got[1] != second {
		t.Fatalf("stored Google accounts changed: %+v %v", got, e)
	}
	blob, e := os.ReadFile(r.path)
	if e != nil {
		t.Fatal(e)
	}
	for _, clear := range [][]byte{[]byte(first.ID), []byte(first.Email), []byte(second.Email)} {
		if bytes.Contains(blob, clear) {
			t.Fatal("account metadata was stored in plaintext")
		}
	}
	wrong := &WindowsAccountRegistry{path: r.path, clientID: "wrong-client"}
	if _, e = wrong.List(); e == nil {
		t.Fatal("other OAuth client adopted account registry")
	}
	blob[len(blob)/2] ^= 0x7F
	if e = os.WriteFile(r.path, blob, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = r.List(); e == nil {
		t.Fatal("corrupt DPAPI registry accepted")
	}
	if e = r.Add(GoogleAccount{ID: "Google-ID-003"}); e == nil {
		t.Fatal("tampered registry was overwritten")
	}
}
func TestDPAPIAccountRegistryConcurrentAddsRemainAtomic(t *testing.T) {
	r := &WindowsAccountRegistry{path: filepath.Join(t.TempDir(), "account-index.dpapi"), clientID: "client"}
	var group sync.WaitGroup
	successes := 0
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			account := GoogleAccount{ID: "account_" + string(rune('A'+i))}
			e := r.Add(account)
			if e == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}(i)
	}
	group.Wait()
	got, e := r.List()
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != successes {
		t.Fatalf("lost updates in concurrent account index: expected=%d actual=%d", successes, len(got))
	}
	if successes == 0 {
		t.Fatal("no Google account metadata survived concurrent registration")
	}
}
func TestDPAPIAccountRegistryRejectsInvalidEmailAndIDs(t *testing.T) {
	r := &WindowsAccountRegistry{path: filepath.Join(t.TempDir(), "index.dpapi"), clientID: "client"}
	for _, a := range []GoogleAccount{
		{ID: "../bad", Email: "foo@example.com"},
		{ID: "abc", Email: "hello\nInjected"},
		{ID: "abc", Email: "abc\x00def"},
	} {
		if e := r.Add(a); e == nil {
			t.Fatalf("invalid Google account registered: %+v", a)
		}
	}
}
