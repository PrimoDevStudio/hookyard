package server

import "sync"

// broker fans captured requests out to live dashboard streams and CLI tunnels.
type broker struct {
	mu   sync.Mutex
	subs map[int64]map[chan []byte]struct{}
}

func newBroker() *broker {
	return &broker{subs: map[int64]map[chan []byte]struct{}{}}
}

func (b *broker) subscribe(endpointID int64) (chan []byte, func()) {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	if b.subs[endpointID] == nil {
		b.subs[endpointID] = map[chan []byte]struct{}{}
	}
	b.subs[endpointID][ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		delete(b.subs[endpointID], ch)
		b.mu.Unlock()
	}
}

// publish never blocks the receiver: a subscriber that cannot keep up misses
// messages rather than slowing down webhook capture.
func (b *broker) publish(endpointID int64, msg []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[endpointID] {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (b *broker) count(endpointID int64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[endpointID])
}
