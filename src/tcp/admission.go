package tcp

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const admissionPruneBatch = 16

type admissionExpiry struct {
	key string
	at  time.Time
}

type admissionExpiryQueue struct {
	entries []admissionExpiry
	head    int
	count   int
}

func (q *admissionExpiryQueue) push(key string, at time.Time) {
	if q.count == len(q.entries) {
		newCap := max(len(q.entries)*2, 16)
		grown := make([]admissionExpiry, newCap)
		if q.count > 0 {
			first := copy(grown, q.entries[q.head:])
			copy(grown[first:], q.entries[:q.head])
		}
		q.entries = grown
		q.head = 0
	}
	tail := (q.head + q.count) % len(q.entries)
	q.entries[tail] = admissionExpiry{key: key, at: at}
	q.count++
}

func (q *admissionExpiryQueue) prune(entries map[string][]time.Time, cutoff time.Time, limit int) {
	for pruned := 0; pruned < limit && q.count > 0; pruned++ {
		item := q.entries[q.head]
		if item.at.After(cutoff) {
			break
		}
		q.entries[q.head] = admissionExpiry{}
		q.head = (q.head + 1) % len(q.entries)
		q.count--
		events, exists := entries[item.key]
		if !exists {
			continue
		}
		events = pruneAdmissions(events, cutoff)
		if len(events) == 0 {
			delete(entries, item.key)
		} else {
			entries[item.key] = events
		}
	}
	if q.count == 0 {
		if len(q.entries) > 1024 {
			q.entries = nil
		}
		q.head = 0
	}
}

type admissionLimiter struct {
	mu          sync.Mutex
	sources     map[string][]time.Time
	rooms       map[string][]time.Time
	sourceOrder admissionExpiryQueue
	roomOrder   admissionExpiryQueue
	sourceLimit int
	roomLimit   int
	window      time.Duration
	now         func() time.Time
}

func newAdmissionLimiter(sourceLimit, roomLimit int, window time.Duration) *admissionLimiter {
	return &admissionLimiter{
		sources:     make(map[string][]time.Time),
		rooms:       make(map[string][]time.Time),
		sourceLimit: sourceLimit,
		roomLimit:   roomLimit,
		window:      window,
		now:         time.Now,
	}
}

func (l *admissionLimiter) allow(source, room string) bool {
	allowed, _ := l.allowWithReason(source, room)
	return allowed
}

func (l *admissionLimiter) allowWithReason(source, room string) (bool, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-l.window)
	l.sourceOrder.prune(l.sources, cutoff, admissionPruneBatch)
	l.roomOrder.prune(l.rooms, cutoff, admissionPruneBatch)
	sourceEvents := pruneAdmissions(l.sources[source], cutoff)
	roomEvents := pruneAdmissions(l.rooms[room], cutoff)
	if len(sourceEvents) >= l.sourceLimit {
		l.sources[source] = sourceEvents
		return false, "relay-source-limited"
	}
	l.sources[source] = append(sourceEvents, now)
	l.sourceOrder.push(source, now)
	if len(roomEvents) >= l.roomLimit {
		l.rooms[room] = roomEvents
		return false, "relay-room-limited"
	}
	l.rooms[room] = append(roomEvents, now)
	l.roomOrder.push(room, now)
	return true, ""
}

func pruneAdmissions(events []time.Time, cutoff time.Time) []time.Time {
	first := 0
	for first < len(events) && !events[first].After(cutoff) {
		first++
	}
	return events[first:]
}

func canonicalSource(address net.Addr) string {
	if tcpAddress, ok := address.(*net.TCPAddr); ok {
		return tcpAddress.AddrPort().Addr().Unmap().String()
	}
	host, _, err := net.SplitHostPort(address.String())
	if err != nil {
		return address.String()
	}
	if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
		return parsed.Unmap().String()
	}
	return host
}
