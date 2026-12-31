// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"errors"
	"sync"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
)

// Waiting is a surface without panels, for as long as the console is not found.
type Waiting struct {
	mu          sync.Mutex
	problem     string
	next        int
	subscribers map[int]func(bridge.State, []bridge.Update)
}

// NewWaiting returns a surface that says that the console is being looked for.
func NewWaiting() *Waiting {
	return &Waiting{problem: "searching", subscribers: map[int]func(bridge.State, []bridge.Update){}}
}

// Report tells the browsers what is wrong, with a code of the protocol.
func (w *Waiting) Report(problem string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.problem = problem
	for _, f := range w.subscribers {
		f(bridge.State{Problem: problem}, nil)
	}
}

// Panels implements bridge.Surface.
func (w *Waiting) Panels() []bridge.Panel { return nil }

// Subscribe implements bridge.Surface.
func (w *Waiting) Subscribe(f func(bridge.State, []bridge.Update)) (cancel func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := w.next
	w.next++
	w.subscribers[id] = f
	f(bridge.State{Problem: w.problem}, nil)
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.subscribers, id)
	}
}

// Sensor implements bridge.Surface.
func (w *Waiting) Sensor(int, uint16, float64) error {
	return errors.New("console is not found yet")
}
