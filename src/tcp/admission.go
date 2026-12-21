package tcp

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	admissionPruneBatch = 16
	admissionChunkSize  = 256
)

type admissionExpiry struct {
	key string
	at  time.Time
}

type admissionExpiryChunk struct {
	entries [admissionChunkSize]admissionExpiry
	head    int
	tail    int
	next    *admissionExpiryChunk
}

type admissionExpiryQueue struct {
	head *admissionExpiryChunk
	tail *admissionExpiryChunk
}

func (q *admissionExpiryQueue) push(key string, at time.Time) {
	if q.tail == nil || q.tail.tail == admissionChunkSize {
		chunk := &admissionExpiryChunk{}
		if q.tail == nil {
			q.head = chunk
			q.tail = chunk
		} else {
			q.tail.next = chunk
			q.tail = chunk
		}
	}
	q.tail.entries[q.tail.tail] = admissionExpiry{key: key, at: at}
	q.tail.tail++
}

func (q *admissionExpiryQueue) prune(entries map[string][]time.Time, cutoff time.Time, limit int) {
	for pruned := 0; pruned < limit && q.head != nil && q.head.head < q.head.tail; pruned++ {
		chunk := q.head
		item := chunk.entries[chunk.head]
		if item.at.After(cutoff) {
			break
		}
		chunk.entries[chunk.head] = admissionExpiry{}
		chunk.head++
		if chunk.head == chunk.tail {
			if chunk.next != nil {
				q.head = chunk.next
			} else {
				chunk.head = 0
				chunk.tail = 0
			}
		}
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
