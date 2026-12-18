package drive

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
)

// Only restore a scope from the caller's authenticated, DPAPI-sealed
// enrollment created by NewMutationScope, never from a user-supplied ID.
type MutationEnrollment struct {
	Root   File
	Issued []string
}

func (s *MutationScope) Enrollment() MutationEnrollment {
	m := MutationEnrollment{Root: s.Root}
	for id := range s.issued {
		m.Issued = append(m.Issued, id)
	}
	sort.Strings(m.Issued)
	return m
}
func RestoreMutationScope(c *Client, m MutationEnrollment) (*MutationScope, error) {
	const prefix = "HNDCloudDrive-dynamic-"
	if c == nil || !validID(m.Root.ID) || m.Root.Trashed || m.Root.MimeType != FolderMime || !strings.HasPrefix(m.Root.Name, prefix) || len(m.Root.Name) != len(prefix)+24 || len(m.Issued) > 4096 {
		return nil, errors.New("invalid isolated mutation enrollment")
	}
	if _, e := hex.DecodeString(strings.TrimPrefix(m.Root.Name, prefix)); e != nil {
		return nil, errors.New("invalid enrollment nonce")
	}
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &MutationScope{client: &Client{http: &hc, base: c.base}, Root: m.Root, issued: map[string]bool{}}
	for _, id := range m.Issued {
		if !validID(id) || id == m.Root.ID || s.issued[id] {
			return nil, errors.New("invalid enrolled identity")
		}
		s.issued[id] = true
	}
	return s, nil
}
func (s *MutationScope) Verify(ctx context.Context) error {
	if s.personalAccount != "" {
		account, e := s.client.AccountID(ctx)
		if e != nil {
			return e
		}
		if account != s.personalAccount {
			return errors.New("personal My Drive account changed")
		}
		root, e := s.client.MyDriveRoot(ctx)
		if e != nil {
			return e
		}
		if root != s.Root.ID {
			return errors.New("personal My Drive root changed")
		}
	}
	return s.verifyParent(ctx, s.Root.ID)
}
