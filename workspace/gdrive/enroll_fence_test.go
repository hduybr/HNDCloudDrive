package gdrive

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

type qaPageTransport func(*http.Request) (*http.Response, error)

func (t qaPageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestEnrollmentActivationFencesExactlyBeforeCreateOrAccept(t *testing.T) {
	ctx := context.Background()
	blocked := errors.New("fixture fence stopped")
	readFault := errors.New("fixture read stopped before dispatch")
	for _, scenario := range []string{"absent", "present", "read-fault", "wrong-account"} {
		t.Run(scenario, func(t *testing.T) {
			f, tok := fixture(t)
			f.root = scenario == "present"
			f.wrongAccount = scenario == "wrong-account"
			fenced, posts := 0, 0
			rt := qaPageTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodPost {
					posts++
					if fenced != 1 {
						t.Fatal("POST without the durable fence")
					}
				}
				if scenario == "read-fault" && r.URL.Path == "/drive/v3/files/"+testBinding.FolderID {
					return nil, readFault
				}
				return f.RoundTrip(r)
			})
			fence := func() error { fenced++; return blocked }
			_, err := activateWithFence(ctx, tok, testBinding, rt, fence)
			if scenario == "read-fault" || scenario == "wrong-account" {
				if err == nil || fenced != 0 || posts != 0 {
					t.Fatal("read/identity rejection consumed the attempt", err, fenced, posts)
				}
				return
			}
			if !errors.Is(err, blocked) || fenced != 1 || posts != 0 {
				t.Fatal("fence failure must prevent creation and accepting a root", err, fenced, posts)
			}
			fenced = 0
			_, err = activateWithFence(ctx, tok, testBinding, rt, func() error { fenced++; return nil })
			wantPosts := 0
			if scenario == "absent" {
				wantPosts = 1
			}
			if err != nil || fenced != 1 || posts != wantPosts {
				t.Fatal("wrong verified activation or duplicate POST", err, fenced, posts)
			}
		})
	}
}
