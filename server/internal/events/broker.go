package events

import (
	"encoding/json"
	"sync"
	"time"
)

// Event represents a server-sent event pushed to connected Web console admins.
type Event struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
	Data any    `json:"data,omitempty"`
}

// Broker fans out real-time events to subscribed SSE clients without blocking senders.
type Broker struct {
	mu          sync.RWMutex
	closed      bool
	subscribers map[chan []byte]struct{}
}

// NewBroker creates an SSE event broker.
func NewBroker() *Broker {
	return &Broker{
		subscribers: make(map[chan []byte]struct{}),
	}
}

// Subscribe registers a new buffered subscriber channel and an unsubscribe callback.
func (b *Broker) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	if b.closed {
		close(ch)
		b.mu.Unlock()
		return ch, func() {}
	}
	b.subscribers[ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		if _, ok := b.subscribers[ch]; ok {
			delete(b.subscribers, ch)
			close(ch)
		}
		b.mu.Unlock()
	}
}

// Close terminates all active SSE subscriber streams for fast graceful shutdown.
func (b *Broker) Close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		for ch := range b.subscribers {
			delete(b.subscribers, ch)
			close(ch)
		}
	}
	b.mu.Unlock()
}

// Publish serializes an event and delivers it to all current subscribers, dropping slow consumers.
func (b *Broker) Publish(eventType string, data any) {
	payload, err := json.Marshal(Event{
		Type: eventType,
		TS:   time.Now().UnixMilli(),
		Data: data,
	})
	if err != nil {
		return
	}

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for ch := range b.subscribers {
		select {
		case ch <- payload:
		default:
			// Slow consumer drops an event rather than blocking publishers.
		}
	}
}
