package iowrappers

import (
	"context"
	"sync"
)

// keyedLock is a set of mutexes addressed by name: holders of different keys
// never wait for each other. The zero value is ready to use.
type keyedLock struct {
	mu    sync.Mutex
	slots map[string]*keyedLockSlot
}

type keyedLockSlot struct {
	held    chan struct{} // capacity 1; holding the lock is having sent on it
	holders int           // goroutines holding or waiting, so the slot can be dropped
}

// lock takes the lock for key, waiting for the current holder if there is one.
// waited reports whether it had to. It gives up with ctx's error when ctx ends
// first; unlock is then nil.
func (k *keyedLock) lock(ctx context.Context, key string) (unlock func(), waited bool, err error) {
	k.mu.Lock()
	if k.slots == nil {
		k.slots = make(map[string]*keyedLockSlot)
	}
	slot := k.slots[key]
	if slot == nil {
		slot = &keyedLockSlot{held: make(chan struct{}, 1)}
		k.slots[key] = slot
	}
	slot.holders++
	k.mu.Unlock()

	leave := func() {
		k.mu.Lock()
		slot.holders--
		if slot.holders == 0 {
			delete(k.slots, key)
		}
		k.mu.Unlock()
	}

	select {
	case slot.held <- struct{}{}:
	default:
		waited = true
		select {
		case slot.held <- struct{}{}:
		case <-ctx.Done():
			leave()
			return nil, true, ctx.Err()
		}
	}
	return func() {
		<-slot.held
		leave()
	}, waited, nil
}
