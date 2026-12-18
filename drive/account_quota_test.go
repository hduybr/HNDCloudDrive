package drive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAboutAccountReturnsCorrectGoogleStorageQuota(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/about" || !strings.Contains(r.URL.Query().Get("fields"), "storageQuota(") {
			t.Errorf("invalid Google account quota request: %s", r.URL)
			http.Error(w, "invalid", 400)
			return
		}
		fmt.Fprint(w, `{"user":{"permissionId":"account-id","emailAddress":"example@gmail.com","displayName":"Test Account"},"storageQuota":{"limit":"15000000000","usage":"9245000000","usageInDrive":"7000000000","usageInDriveTrash":"100000000"}}`)
	}))
	defer server.Close()
	c := &Client{http: server.Client(), base: server.URL}
	q, e := c.AboutAccount(context.Background())
	if e != nil || q.AccountID != "account-id" || q.Email != "example@gmail.com" || q.Limit == nil || *q.Limit != 15000000000 || q.Usage != 9245000000 || q.DriveUsage != 7000000000 {
		t.Fatalf("account quota incorrect: %+v %v", q, e)
	}
}

func TestAboutAccountRejectsInvalidAndUnlimitedQuota(t *testing.T) {
	for _, s := range []struct {
		label, body string
		wantErr     bool
	}{
		{"unlimited", `{"user":{"permissionId":"account-id"},"storageQuota":{"usage":"0"}}`, false},
		{"overflow", `{"user":{"permissionId":"account-id"},"storageQuota":{"usage":"99999999999999999999999"}}`, true},
		{"negative", `{"user":{"permissionId":"account-id"},"storageQuota":{"limit":"-1"}}`, true},
		{"non-numeric", `{"user":{"permissionId":"account-id"},"storageQuota":{"limit":"3GB"}}`, true},
		{"wrong-account", `{"user":{"permissionId":""},"storageQuota":{"usage":"42"}}`, true},
		{"inconsistent", `{"user":{"permissionId":"account-id"},"storageQuota":{"usage":"12","usageInDrive":"20"}}`, true},
	} {
		t.Run(s.label, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, s.body) }))
			defer srv.Close()
			c := &Client{http: srv.Client(), base: srv.URL}
			quota, e := c.AboutAccount(context.Background())
			if (e != nil) != s.wantErr {
				t.Fatalf("result mismatch: %+v %v", quota, e)
			}
			if !s.wantErr && quota.Limit != nil {
				t.Fatalf("missing limit should remain unknown, not fabricated: %+v", quota)
			}
		})
	}
}
