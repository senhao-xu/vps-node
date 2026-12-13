package web

import "sync"

type eventSub struct {
	signals     chan struct{}
	done        chan struct{}
	doneClosed  bool
	sessionHash string
}

type eventsBroker struct {
	mu     sync.Mutex
	subs   []*eventSub
	active int
	max    int
	closed bool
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
	if b.closed || b.active >= b.max {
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
	ch, _, cancel := b.subscribeSession("")
	return ch, cancel
}

func (b *eventsBroker) subscribeSession(sessionHash string) (<-chan struct{}, <-chan struct{}, func()) {
	sub := &eventSub{
		signals:     make(chan struct{}, 1),
		done:        make(chan struct{}),
		sessionHash: sessionHash,
	}
	b.mu.Lock()
	if b.closed {
		sub.doneClosed = true
		close(sub.done)
	} else {
		b.subs = append(b.subs, sub)
	}
	b.mu.Unlock()
	return sub.signals, sub.done, func() { b.cancel(sub) }
}

func (b *eventsBroker) cancel(target *eventSub) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, sub := range b.subs {
		if sub == target {
			b.subs = append(b.subs[:i], b.subs[i+1:]...)
			close(sub.signals)
			return
		}
	}
}

func (b *eventsBroker) revokeSession(sessionHash string) {
	if sessionHash == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.subs {
		if sub.sessionHash == sessionHash && !sub.doneClosed {
			sub.doneClosed = true
			close(sub.done)
		}
	}
}

func (b *eventsBroker) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, sub := range b.subs {
		if !sub.doneClosed {
			sub.doneClosed = true
			close(sub.done)
		}
	}
}

func (b *eventsBroker) publish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.subs {
		select {
		case sub.signals <- struct{}{}:
		default:
		}
	}
}

func (b *eventsBroker) subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}
