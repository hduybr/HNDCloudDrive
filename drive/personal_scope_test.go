package drive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPersonalWriterEnrollmentRequiresActualMyDriveAndOAuthIdentity(t *testing.T) {
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/about":
			_, _ = w.Write([]byte(`{"user":{"permissionId":"account-test-001"}}`))
		case "/files/root":
			_, _ = w.Write([]byte(`{"id":"true-root-001","mimeType":"application/vnd.google-apps.folder","trashed":false}`))
		case "/files/true-root-001":
			_, _ = w.Write([]byte(`{"id":"true-root-001","name":"My Drive","version":"7","mimeType":"application/vnd.google-apps.folder","trashed":false}`))
		case "/files/generateIds":
			_, _ = w.Write([]byte(`{"ids":["reserved-new-id"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("{}"))
		}
	}))
	defer server.Close()
	c := &Client{http: server.Client(), base: server.URL}
	index := NamespaceIndex{RootID: "true-root-001", Cursor: "test-token",
		Nodes: map[string]NamespaceNode{}, Departed: map[string]NamespaceNode{}}
	ctx := context.Background()
	if _, e := NewPersonalMutationScope(ctx, c, "wrong-account", index, nil); e == nil {
		t.Fatal("writer accepted a different Google account")
	}
	wrong := index
	wrong.RootID = "forged-root-001"
	if _, e := NewPersonalMutationScope(ctx, c, "account-test-001", wrong, nil); e == nil {
		t.Fatal("writer accepted an arbitrary Google root")
	}
	if _, e := NewPersonalMutationScope(ctx, c, "account-test-001", index, []string{"root/../bad"}); e == nil {
		t.Fatal("writer accepted a forged reserved remote ID")
	}
	scope, e := NewPersonalMutationScope(ctx, c, "account-test-001", index, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = scope.Verify(ctx); e != nil {
		t.Fatal(e)
	}
	id, e := scope.Reserve(ctx)
	if e != nil || id != "reserved-new-id" {
		t.Fatalf("generated ID missing: %s %v", id, e)
	}
	ids, e := scope.PersonalReservations()
	if e != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("reservation not retained: %v %v", ids, e)
	}
	scope2, e := NewPersonalMutationScope(ctx, c, "account-test-001", index, ids)
	if e != nil {
		t.Fatal(e)
	}
	if !scope2.issued[id] || !scope2.reserved[id] {
		t.Fatal("offline reserved ID not recovered")
	}
	if e = scope2.IncludePersonalIndex(index); e != nil {
		t.Fatal(e)
	}
	if e = scope2.Verify(ctx); e != nil {
		t.Fatal(e)
	}
	if calls["/about"] == 0 || calls["/files/root"] == 0 || calls["/files/true-root-001"] == 0 {
		b, _ := json.Marshal(calls)
		t.Fatalf("missing account/Drive root verification: %s", b)
	}
	if _, e = scope2.PersonalReservations(); e != nil && strings.TrimSpace(e.Error()) == "" {
		t.Fatal("invalid reservation error")
	}
}
