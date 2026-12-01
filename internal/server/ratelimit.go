package server

import (
	"sync"
	"time"
)

// limiter is a per-key token bucket.
type limiter struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	max    int
	now    func() time.Time
	bucket map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(perMinute, burst int, now func() time.Time) *limiter {
	if burst < 1 {
		burst = 1
	}
	return &limiter{rate: float64(perMinute) / 60, burst: float64(burst), max: 50000, now: now, bucket: map[string]*bucket{}}
}

// allow takes one token for key. A limiter with rate 0 allows everything.
func (l *limiter) allow(key string) bool {
	if l.rate == 0 {
		return true
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucket[key]
	if b == nil {
		if len(l.bucket) >= l.max {
			l.sweep(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.bucket[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep forgets idle buckets (full ones); when everything is busy it starts over so memory stays bounded.
func (l *limiter) sweep(now time.Time) {
	for k, b := range l.bucket {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.burst {
			delete(l.bucket, k)
		}
	}
	if len(l.bucket) >= l.max {
		l.bucket = map[string]*bucket{}
	}
}
