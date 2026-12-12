package web

import "sync"

type eventsBroker struct {
	mu     sync.Mutex
	subs   []chan struct{}
	active int
	max    int
}

func newEventsBroker(max int) *eventsBroker {
	if max < 1 {
		max = sseMaxClientsDefault
	}
	return &eventsBroker{max: max}
}

func (b *eventsBroker) acquire() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active >= b.max {
		return false
	}
	b.active++
	return true
}

func (b *eventsBroker) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active--
}

func (b *eventsBroker) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	b.subs = append(b.subs, ch)
	b.mu.Unlock()
	return ch, func() { b.cancel(ch) }
}

func (b *eventsBroker) cancel(ch chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, sub := range b.subs {
		if sub == ch {
			b.subs = append(b.subs[:i], b.subs[i+1:]...)
			close(ch)
			return
		}
	}
}

func (b *eventsBroker) publish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range b.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (b *eventsBroker) subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}
