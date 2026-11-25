package server

import (
	"testing"
	"time"
)

func TestLoginWindow(t *testing.T) {
	l := limiter{clients: map[string]bucket{}}
	now := time.Now()
	for i := 0; i < 10; i++ {
		if !l.allow("local", now) {
			t.Fatal("blocked early")
		}
	}
	if l.allow("local", now) || !l.allow("another", now) || !l.allow("local", now.Add(time.Minute)) {
		t.Fatal("incorrect rate-limit window")
	}
}
