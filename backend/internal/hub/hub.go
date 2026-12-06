// Package hub fans events out to Server-Sent Events clients.
//
// Design:
//   - Publish never blocks. Each client has its own bounded queue; a slow client
//     can only hurt itself.
//   - When a client's queue overflows, events are coalesced by key (newest
//     telemetry per device wins). If it still overflows the client is dropped and
//     its browser reconnects and resumes.
//   - Every event gets an id "<boot>-<seq>". A ring buffer of recent events lets a
//     reconnecting browser resume from Last-Event-ID without gaps. If the id is from
//     another boot or too old, the client is told to reset (refetch history).
package hub

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"iot-telemetry/backend/internal/metrics"
)

// Event is one SSE message.
type Event struct {
	ID   string
	Seq  uint64
	Type string
	Key  string // coalescing key; empty means never coalesce
	Data []byte
}

// Hub is safe for concurrent use.
type Hub struct {
	mu       sync.Mutex
	boot     string
	seq      uint64
	ring     []Event
	ringNext int
	ringLen  int
	clients  map[*Client]struct{}
	closed   bool
	maxQueue int
	m        *metrics.Metrics
}

// New creates a hub that remembers the last replay events for resume.
func New(replay int, m *metrics.Metrics) *Hub {
	if replay < 1 {
		replay = 1
	}
	return &Hub{
		boot:     strconv.FormatInt(time.Now().UnixMilli(), 36),
		ring:     make([]Event, replay),
		clients:  map[*Client]struct{}{},
		maxQueue: 512,
		m:        m,
	}
}

// Boot identifies this process; ids from another boot cannot be resumed.
func (h *Hub) Boot() string { return h.boot }

// Client is one connected browser.
type Client struct {
	mu      sync.Mutex
	queue   []Event
	notify  chan struct{} // capacity 1: "there is something in the queue"
	done    chan struct{} // closed when the hub drops or closes this client
	dropped bool
}

// Notify fires when events are waiting.
func (c *Client) Notify() <-chan struct{} { return c.notify }

// Done is closed when the hub ends this client (shutdown or too slow).
func (c *Client) Done() <-chan struct{} { return c.done }

// Drain returns and clears queued events.
func (c *Client) Drain() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.queue
	c.queue = nil
	return q
}

// Publish marshals v and sends it to every client. It never blocks on a client.
func (h *Hub) Publish(typ, key string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.seq++
	ev := Event{ID: h.boot + "-" + strconv.FormatUint(h.seq, 10), Seq: h.seq, Type: typ, Key: key, Data: data}
	h.ring[h.ringNext] = ev
	h.ringNext = (h.ringNext + 1) % len(h.ring)
	h.ringLen = min(h.ringLen+1, len(h.ring))
	var slow []*Client
	for c := range h.clients {
		if !c.push(ev, h.maxQueue) {
			slow = append(slow, c)
		}
	}
	for _, c := range slow {
		h.dropLocked(c)
		h.m.SSEClientsDropped.Inc()
	}
	h.mu.Unlock()
	h.m.SSEEvents.Inc()
}

func (c *Client) push(ev Event, maxQueue int) bool {
	c.mu.Lock()
	if len(c.queue) >= maxQueue {
		c.queue = coalesce(c.queue)
	}
	ok := len(c.queue) < maxQueue
	if ok {
		c.queue = append(c.queue, ev)
	}
	c.mu.Unlock()
	if ok {
		select {
		case c.notify <- struct{}{}:
		default:
		}
	}
	return ok
}

// coalesce keeps only the newest event per key, preserving order of first appearance.
func coalesce(q []Event) []Event {
	last := map[string]int{}
	for i, e := range q {
		if e.Key != "" {
			last[e.Key] = i
		}
	}
	out := q[:0:0]
	for i, e := range q {
		if e.Key == "" || last[e.Key] == i {
			out = append(out, e)
		}
	}
	return out
}

// Subscribe registers a client. lastEventID is what the browser sent on reconnect.
// It returns the backlog to send first, and reset=true when the browser must
// refetch history because the gap cannot be replayed.
func (h *Hub) Subscribe(lastEventID string) (c *Client, backlog []Event, reset bool) {
	c = &Client{notify: make(chan struct{}, 1), done: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(c.done)
		return c, nil, false
	}
	h.clients[c] = struct{}{}
	h.m.SSEClients.Set(float64(len(h.clients)))

	if lastEventID == "" {
		return c, nil, false
	}
	boot, seqStr, ok := strings.Cut(lastEventID, "-")
	seq, err := strconv.ParseUint(seqStr, 10, 64)
	if !ok || err != nil || boot != h.boot {
		return c, nil, true // different process (restart) or garbage id
	}
	oldest := h.seq - uint64(h.ringLen) + 1
	if seq+1 < oldest {
		return c, nil, true // fell out of the ring
	}
	for i := 0; i < h.ringLen; i++ {
		ev := h.ring[(h.ringNext-h.ringLen+i+len(h.ring))%len(h.ring)]
		if ev.Seq > seq {
			backlog = append(backlog, ev)
		}
	}
	return c, backlog, false
}

// Unsubscribe removes a client (called when its HTTP request ends).
func (h *Hub) Unsubscribe(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropLocked(c)
}

func (h *Hub) dropLocked(c *Client) {
	if _, ok := h.clients[c]; !ok {
		return
	}
	delete(h.clients, c)
	c.mu.Lock()
	if !c.dropped {
		c.dropped = true
		close(c.done)
	}
	c.mu.Unlock()
	h.m.SSEClients.Set(float64(len(h.clients)))
}

// Close ends every client stream. Used during graceful shutdown, because
// http.Server.Shutdown does not interrupt long-lived handlers by itself.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for c := range h.clients {
		h.dropLocked(c)
	}
}
