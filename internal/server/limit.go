package server

import (
	"sync"
	"time"
)

type bucket struct {
	attempts int
	end      time.Time
}
type limiter struct {
	sync.Mutex
	clients   map[string]bucket
	nextSweep time.Time
	// max requests per key and minute; zero means 10.
	max int
}

func (l *limiter) allow(ip string, now time.Time) bool {
	l.Lock()
	defer l.Unlock()
	if !now.Before(l.nextSweep) {
		for k, v := range l.clients {
			if !now.Before(v.end) {
				delete(l.clients, k)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}
	b := l.clients[ip]
	if !now.Before(b.end) {
		if len(l.clients) >= 4096 && b.end.IsZero() {
			return false
		}
		b = bucket{end: now.Add(time.Minute)}
	}
	limit := l.max
	if limit == 0 {
		limit = 10
	}
	if b.attempts >= limit {
		return false
	}
	b.attempts++
	l.clients[ip] = b
	return true
}
