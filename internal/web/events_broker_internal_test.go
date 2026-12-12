package web

import (
	"sync"
	"testing"
	"time"
)

func TestEventsBrokerPublishReachesSubscriber(t *testing.T) {
	b := newEventsBroker(2)
	ch, cancel := b.subscribe()
	defer cancel()

	b.publish()
	select {
	case <-ch:
	default:
		t.Fatal("signal lost")
	}

	b.publish()
	b.publish()
	select {
	case <-ch:
	default:
		t.Fatal("expected exactly one buffered signal")
	}
	select {
	case <-ch:
		t.Fatal("burst must collapse into one signal")
	default:
	}
}

func TestEventsBrokerCancelDeregisters(t *testing.T) {
	b := newEventsBroker(2)
	ch, cancel := b.subscribe()
	if b.subscribers() != 1 {
		t.Fatalf("subscribers = %d, want 1", b.subscribers())
	}
	cancel()
	if b.subscribers() != 0 {
		t.Fatalf("subscribers after cancel = %d, want 0", b.subscribers())
	}
	if _, ok := <-ch; ok {
		t.Fatal("cancel must close the subscriber channel")
	}
	cancel()
	if b.subscribers() != 0 {
		t.Fatalf("double cancel changed subscriber count to %d", b.subscribers())
	}
}

func TestEventsBrokerAcquireHonorsCap(t *testing.T) {
	b := newEventsBroker(1)
	if !b.acquire() {
		t.Fatal("first client must acquire the slot")
	}
	if b.acquire() {
		t.Fatal("client beyond the cap must be rejected")
	}
	b.release()
	if !b.acquire() {
		t.Fatal("released slot must be reusable")
	}
	b.release()
}

func TestEventsBrokerPublishAfterCancelDoesNotPanic(t *testing.T) {
	b := newEventsBroker(2)
	ch, cancel := b.subscribe()
	cancel()
	b.publish()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("cancelled channel must stay closed")
		}
	default:
		t.Fatal("cancelled channel must be closed and readable")
	}
}

func TestEventsBrokerConcurrentPublishAndCancelLeavesNothingBehind(t *testing.T) {
	b := newEventsBroker(8)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, cancel := b.subscribe()
			b.publish()
			time.Sleep(time.Millisecond)
			cancel()
			<-ch
		}()
	}
	wg.Wait()
	if b.subscribers() != 0 {
		t.Fatalf("subscribers left = %d, want 0", b.subscribers())
	}
}
