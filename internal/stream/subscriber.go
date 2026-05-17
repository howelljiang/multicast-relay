package stream

import (
	"sync/atomic"
)

// SubStats tracks per-subscriber statistics.
type SubStats struct {
	FragmentsSent    uint64
	BytesSent        uint64
	DroppedFragments uint64
}

// Subscriber represents a single client watching a stream.
type Subscriber struct {
	ID    string
	ch    chan []byte
	ctx   struct {
		done chan struct{}
	}
	Stats  SubStats
	closed int32
}

// NewSubscriber creates a new subscriber with a buffered fragment channel.
func NewSubscriber(id string) *Subscriber {
	return &Subscriber{
		ID: id,
		ch: make(chan []byte, 16),
		ctx: struct{ done chan struct{} }{
			done: make(chan struct{}),
		},
	}
}

// Ch returns the fragment channel.
func (s *Subscriber) Ch() <-chan []byte {
	return s.ch
}

// Send pushes a fragment to the subscriber. Returns false if the channel is full (fragment dropped).
func (s *Subscriber) Send(data []byte) bool {
	if atomic.LoadInt32(&s.closed) == 1 {
		return false
	}
	select {
	case s.ch <- data:
		atomic.AddUint64(&s.Stats.FragmentsSent, 1)
		atomic.AddUint64(&s.Stats.BytesSent, uint64(len(data)))
		return true
	default:
		atomic.AddUint64(&s.Stats.DroppedFragments, 1)
		return false
	}
}

// Done returns a channel that is closed when the subscriber is closed.
func (s *Subscriber) Done() <-chan struct{} {
	return s.ctx.done
}

// Close closes the subscriber.
func (s *Subscriber) Close() {
	if atomic.CompareAndSwapInt32(&s.closed, 0, 1) {
		close(s.ctx.done)
		close(s.ch)
	}
}
