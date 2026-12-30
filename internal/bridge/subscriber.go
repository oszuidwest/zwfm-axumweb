// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"slices"
	"sync"
)

// batch is one call to a subscriber.
type batch struct {
	state   State
	updates []Update
}

// subscriber has its own goroutine and queue, so that a slow one holds up nobody.
// The mutex of the bridge guards queue and closed.
type subscriber struct {
	f      func(State, []Update)
	queue  []batch
	closed bool
	cond   *sync.Cond
}

// Subscribe implements Surface. The calls come from another goroutine. One that
// already started may still finish after cancel returns.
func (b *Bridge) Subscribe(f func(State, []Update)) (cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := &subscriber{f: f, cond: sync.NewCond(&b.mu)}
	b.subscribers[s] = true
	first := batch{state: b.state}
	if b.state.Rack {
		first.updates = b.known()
	}
	s.queue = []batch{first}
	go s.run()
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		s.closed = true
		delete(b.subscribers, s)
		s.cond.Signal()
	}
}

func (s *subscriber) run() {
	for {
		s.cond.L.Lock()
		for len(s.queue) == 0 && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.cond.L.Unlock()
			return
		}
		next := s.queue[0]
		s.queue = s.queue[1:]
		s.cond.L.Unlock()
		s.f(next.state, next.updates)
	}
}

// add queues a change. While the subscriber is busy only the newest value of each
// object is kept, so the queue stays small. That Rack was false is never lost.
func (s *subscriber) add(state State, updates []Update) {
	last := len(s.queue) - 1
	switch {
	case !state.Rack:
		s.queue = []batch{{state: state}} // everything before is stale
	case last < 0 || !s.queue[last].state.Rack:
		s.queue = append(s.queue, batch{state, slices.Clone(updates)})
	default:
		waiting := &s.queue[last]
		waiting.state = state
		for _, u := range updates {
			same := func(old Update) bool { return old.Panel == u.Panel && old.Object == u.Object }
			if i := slices.IndexFunc(waiting.updates, same); i >= 0 {
				waiting.updates[i] = u
			} else {
				waiting.updates = append(waiting.updates, u)
			}
		}
	}
	s.cond.Signal()
}
