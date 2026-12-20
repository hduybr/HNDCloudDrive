//go:build windows && amd64

package main

import (
	"context"
	"sync"
	"time"
)

// Use one cooldown per verified drive across background quota reads,
// connection checks and sync in this process. No credentials are stored.
type msDriveContext struct{}

var msPause = struct {
	sync.Mutex
	until map[string]time.Time
}{until: make(map[string]time.Time)}

func pauseMS(key string, d time.Duration) {
	if key == "" || d <= 0 {
		return
	}
	end := time.Now().Add(d)
	msPause.Lock()
	defer msPause.Unlock()
	if msPause.until[key].Before(end) {
		msPause.until[key] = end
	}
}
func msRemaining(key string) time.Duration {
	if key == "" {
		return 0
	}
	msPause.Lock()
	defer msPause.Unlock()
	t, ok := msPause.until[key]
	if !ok {
		return 0
	}
	if left := time.Until(t); left > 0 {
		return left
	}
	delete(msPause.until, key)
	return 0
}
func driveContext(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, msDriveContext{}, key)
}
