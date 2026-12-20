package gdrive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

// PrepareEnrollment reserves a stable root ID without creating a folder.
// Persist the returned binding under the purpose/account-specific local
// protection before calling ActivateEnrollment. It is never a folder picker.
func PrepareEnrollment(ctx context.Context, src oauth2.TokenSource, permissionID string, s workspace.Scope) (Binding, error) {
	return prepare(ctx, src, permissionID, s, http.DefaultTransport)
}

func prepare(ctx context.Context, src oauth2.TokenSource, permissionID string, s workspace.Scope, rt http.RoundTripper) (Binding, error) {
	b := Binding{Scope: s, PermissionID: permissionID, FolderID: "pending"}
	if src == nil || rt == nil || !validBinding(b) {
		return Binding{}, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: b}
	client, e := a.lease(ctx)
	if e != nil {
		return Binding{}, e
	}
	b.FolderID, e = generate(ctx, client)
	if e != nil {
		return Binding{}, e
	}
	return b, nil
}

// ActivateEnrollment may create a single new folder for the already persisted
// binding. Retrying uses the same ID or verifies the exact former creation.
func ActivateEnrollment(ctx context.Context, src oauth2.TokenSource, b Binding) (*Adapter, error) {
	return activate(ctx, src, b, http.DefaultTransport)
}

// ActivateDesktopEnrollment runs the caller's durable one-shot fence immediately
// before a root create, or before accepting a root already verified at its exact ID.
func ActivateDesktopEnrollment(ctx context.Context, src oauth2.TokenSource, b Binding, fence func() error) (*Adapter, error) {
	if fence == nil {
		return nil, ErrEnrollment
	}
	return activateWithFence(ctx, src, b, http.DefaultTransport, fence)
}

func activate(ctx context.Context, src oauth2.TokenSource, b Binding, rt http.RoundTripper) (*Adapter, error) {
	return activateWithFence(ctx, src, b, rt, nil)
}

func activateWithFence(ctx context.Context, src oauth2.TokenSource, b Binding, rt http.RoundTripper, fence func() error) (*Adapter, error) {
	if src == nil || rt == nil || !validBinding(b) {
		return nil, ErrEnrollment
	}
	a := &Adapter{src: src, rt: rt, binding: b, known: map[string]workspace.Revision{}}
	if _, e := a.verified(ctx); e == nil {
		if fence != nil {
			if e = fence(); e != nil {
				return nil, e
			}
		}
		return a, nil
	} else if e != httpStatus(http.StatusNotFound) {
		return nil, e
	}
	client, e := a.lease(ctx)
	if e != nil {
		return nil, e
	}
	payload, e := json.Marshal(map[string]any{"id": b.FolderID, "name": rootName(b.Scope), "mimeType": folderType, "appProperties": props(b.Scope, "root", "", "", "")})
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if fence != nil {
		if e = fence(); e != nil {
			return nil, e
		}
	}
	raw, e := request(ctx, client, http.MethodPost, api+"/files", url.Values{"fields": {"id"}}, "application/json; charset=UTF-8", payload, maxJSON)
	if e != nil && e != httpStatus(http.StatusConflict) {
		return nil, e
	}
	if e == nil {
		var got struct{ ID string }
		if json.Unmarshal(raw, &got) != nil || got.ID != b.FolderID {
			return nil, ErrEnrollment
		}
	}
	if _, e = a.verified(ctx); e != nil {
		return nil, e
	}
	return a, nil
}
