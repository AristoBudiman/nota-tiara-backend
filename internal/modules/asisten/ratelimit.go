package asisten

import (
	"sync"
	"time"
)

type AdminRateLimiter struct {
	mu      sync.Mutex
	maxReq  int
	window  time.Duration
	entries map[uint][]time.Time
}

func NewAdminRateLimiter(maxReq int, window time.Duration) *AdminRateLimiter {
	return &AdminRateLimiter{
		maxReq:  maxReq,
		window:  window,
		entries: make(map[uint][]time.Time),
	}
}

func (rl *AdminRateLimiter) Allow(adminID uint, now time.Time) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := now.Add(-rl.window)
	prev := rl.entries[adminID]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rl.maxReq {
		rl.entries[adminID] = kept
		return false
	}
	kept = append(kept, now)
	rl.entries[adminID] = kept
	return true
}

func (rl *AdminRateLimiter) Reset() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.entries = make(map[uint][]time.Time)
}
