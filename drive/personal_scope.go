package drive

import (
	"context"
	"errors"
	"net/http"
	"sort"
)

// NewPersonalMutationScope enrolls the currently authenticated My Drive
// namespace for the same conditional create/update/rename engine as the
// generated fixture. It accepts NO free-form filesystem paths or account
// IDs as cloud permissions: root and account must be independently confirmed
// by Google, and each existing file must be in the validated change catalog.
//
// queuedIDs are *only* IDs reserved by the app in a DPAPI-sealed C: queue
// before an interrupted create; they must not be newly invented at startup.
func NewPersonalMutationScope(ctx context.Context, c *Client, account string, index NamespaceIndex, queuedIDs []string) (*MutationScope, error) {
	if c == nil || c.http == nil || account == "" || len(queuedIDs) > 4096 {
		return nil, errors.New("invalid personal My Drive enrollment")
	}
	if e := index.Validate(DefaultNamespaceLimits()); e != nil {
		return nil, e
	}
	a, e := c.AccountID(ctx)
	if e != nil {
		return nil, e
	}
	if a != account {
		return nil, errors.New("personal writer account does not match OAuth session")
	}
	rootID, e := c.MyDriveRoot(ctx)
	if e != nil {
		return nil, e
	}
	if rootID != index.RootID {
		return nil, errors.New("personal writer My Drive identity mismatch")
	}
	root, e := c.Metadata(ctx, rootID)
	if e != nil {
		return nil, e
	}
	if root.Trashed || root.MimeType != FolderMime || root.ID != index.RootID {
		return nil, errors.New("personal writer root is not an active Google folder")
	}
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	scope := &MutationScope{client: &Client{http: &hc, base: c.base}, Root: root,
		issued: map[string]bool{}, reserved: map[string]bool{}, personalAccount: account}
	for id, n := range index.Nodes {
		if id != n.File.ID || n.File.Trashed {
			return nil, errors.New("personal writer catalog changed")
		}
		scope.issued[id] = true
	}
	for _, id := range queuedIDs {
		if !validID(id) || id == rootID || scope.reserved[id] {
			return nil, errors.New("invalid durable personal writer ID")
		}
		scope.issued[id] = true
		scope.reserved[id] = true
	}
	return scope, nil
}
func (s *MutationScope) PersonalReservations() ([]string, error) {
	if s == nil || s.personalAccount == "" {
		return nil, errors.New("not a personal writer")
	}
	ids := make([]string, 0, len(s.reserved))
	for id := range s.reserved {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
func (s *MutationScope) IncludePersonalIndex(index NamespaceIndex) error {
	if s == nil || s.personalAccount == "" || index.RootID != s.Root.ID {
		return errors.New("personal scope root changed")
	}
	if e := index.Validate(DefaultNamespaceLimits()); e != nil {
		return e
	}
	for id := range index.Nodes {
		s.issued[id] = true
	}
	return nil
}
