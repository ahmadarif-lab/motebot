package bot

import (
	"sync"
	"time"
)

// limiter counts events in a sliding hour.
type limiter struct {
	mu   sync.Mutex
	seen map[string][]time.Time
	now  func() time.Time
}

func newLimiter() *limiter { return &limiter{seen: map[string][]time.Time{}, now: time.Now} }

type quota struct {
	key string
	max int // 0 = no limit
}

// take records one event if every quota still has room.
func (l *limiter) take(quotas ...quota) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-time.Hour)
	for _, q := range quotas {
		kept := l.seen[q.key][:0]
		for _, t := range l.seen[q.key] {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		l.seen[q.key] = kept
		if q.max > 0 && len(kept) >= q.max {
			return false
		}
	}
	for _, q := range quotas {
		if q.max > 0 {
			l.seen[q.key] = append(l.seen[q.key], now)
		}
	}
	return true
}
