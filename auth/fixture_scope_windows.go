//go:build windows

package auth

import (
	"encoding/json"
	"errors"
)

// The write-enabled test namespace must originate from the initializer, not
// a caller-supplied Drive ID. Bind its manifest to DPAPI, this OAuth client
// and the previously verified Drive account. No tokens are included.
type fixtureScopeEnvelope struct {
	Purpose, Client, Account string
	Payload                  []byte
}

func (s *WindowsStore) SealFixtureScope(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > 512<<10 {
		return nil, errors.New("invalid fixture scope size")
	}
	account, e := s.cacheBinding()
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(fixtureScopeEnvelope{Purpose: "HND isolated worker preview 14", Client: s.clientID, Account: account, Payload: data})
	if e != nil {
		return nil, e
	}
	return protect(raw, true)
}
func (s *WindowsStore) UnsealFixtureScope(raw []byte) ([]byte, error) {
	account, e := s.cacheBinding()
	if e != nil {
		return nil, e
	}
	decoded, e := protect(raw, false)
	if e != nil {
		return nil, e
	}
	defer clear(decoded)
	var record fixtureScopeEnvelope
	if json.Unmarshal(decoded, &record) != nil || record.Purpose != "HND isolated worker preview 14" || record.Client != s.clientID || record.Account != account || len(record.Payload) == 0 || len(record.Payload) > 512<<10 {
		return nil, errors.New("fixture scope account or client mismatch")
	}
	return record.Payload, nil
}
