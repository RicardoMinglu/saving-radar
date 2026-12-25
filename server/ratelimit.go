package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SlidingWindowLimiter enforces per-key request limits within a rolling time window.
type SlidingWindowLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func NewSlidingWindowLimiter(limit int, window time.Duration) *SlidingWindowLimiter {
	return &SlidingWindowLimiter{
		limit:  limit,
		window: window,
		hits:   make(map[string][]time.Time),
	}
}

func (l *SlidingWindowLimiter) Allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	timestamps := l.hits[key]
	valid := timestamps[:0]
	for _, ts := range timestamps {
		if ts.After(cutoff) {
			valid = append(valid, ts)
		}
	}
	if len(valid) >= l.limit {
		l.hits[key] = valid
		return false
	}
	valid = append(valid, now)
	l.hits[key] = valid
	return true
}

// ConvertCache caches upstream affiliate link/code conversions to protect API quotas.
type ConvertCache struct {
	mu    sync.RWMutex
	items map[string]cachedConvert
}

type cachedConvert struct {
	resp      ConvertResponse
	expiresAt time.Time
}

func NewConvertCache() *ConvertCache {
	return &ConvertCache{
		items: make(map[string]cachedConvert),
	}
}

func (c *ConvertCache) Get(key string) (ConvertResponse, bool) {
	c.mu.RLock()
	item, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(item.expiresAt) {
		return ConvertResponse{}, false
	}
	resp := item.resp
	resp.Cached = true
	return resp, true
}

func (c *ConvertCache) Set(key string, resp ConvertResponse, ttl time.Duration) {
	exp := time.Now().Add(ttl)
	resp.ExpiresAt = exp.Format(time.RFC3339)
	c.mu.Lock()
	c.items[key] = cachedConvert{resp: resp, expiresAt: exp}
	c.mu.Unlock()
}

func (c *ConvertCache) Size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.items)
}

func clientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			return strings.TrimSpace(parts[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func hashIP(ip, salt string) string {
	sum := sha256.Sum256([]byte(salt + "|" + ip))
	return hex.EncodeToString(sum[:12])
}
