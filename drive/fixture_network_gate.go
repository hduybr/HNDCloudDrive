package drive

import (
	"errors"
	"net/http"
	"sync/atomic"
)

// Test-only transport fault injection. The authenticated client is copied;
// no adapter, firewall, system proxy or other application is changed.
type FixtureNetworkGate struct {
	inner    http.RoundTripper
	Offline  atomic.Bool
	Rejected atomic.Int64
}

func (g *FixtureNetworkGate) RoundTrip(r *http.Request) (*http.Response, error) {
	if g.Offline.Load() {
		g.Rejected.Add(1)
		return nil, errors.New("fixture network unavailable")
	}
	return g.inner.RoundTrip(r)
}
func (c *Client) WithFixtureNetworkGate() (*Client, *FixtureNetworkGate) {
	hc := *c.http
	inner := hc.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	gate := &FixtureNetworkGate{inner: inner}
	hc.Transport = gate
	return &Client{http: &hc, base: c.base}, gate
}
