// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"math"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

// client is one connected browser.
type client struct {
	conn  *websocket.Conn
	addr  string
	token string        // session
	wake  chan struct{} // there is something to send
	gone  chan struct{} // the console dropped out

	// Guarded by Server.mu.
	user        access.User
	unsubscribe func()
	pressed     map[key]time.Time // held buttons, with the last press or repeat
	idle        *time.Timer
	last        time.Time // last operation

	// What the browser still has to hear. Only the newest value per object is
	// kept, so a slow browser never costs more memory than one full state.
	mu        sync.Mutex
	me        meMessage // who is looking; sent first, and again when it changes
	meDue     bool
	people    []visitor // who has the page open
	peopleDue bool
	source    *source
	helloDue  bool // panels and labels
	known     bool // the first state of this source has arrived
	state     bridge.State
	rackLost  bool // the console was away since the last status
	operating bool
	busy      bool
	notice    string // code for this browser only, sent once
	statusDue bool
	sets      map[key]any
	touches   map[key]touch
}

// touch tells that somebody holds a control, or has just let go of it or used it.
type touch struct {
	held bool
	name string
}

// follow subscribes to a source and forgets everything of the previous one.
// Server.mu is held.
func (c *client) follow(src *source) {
	c.mu.Lock()
	c.source, c.helloDue, c.known = src, true, false
	clear(c.sets)
	clear(c.touches)
	c.signal()
	c.mu.Unlock()
	c.unsubscribe = src.surface.Subscribe(func(state bridge.State, updates []bridge.Update) {
		c.update(src, state, updates)
	})
}

// update receives the state and values of a source. It never blocks.
func (c *client) update(src *source, state bridge.State, updates []bridge.Update) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if src != c.source { // a last call from the previous source
		return
	}
	if !c.known || state != c.state {
		c.statusDue = true
	}
	if !state.Rack {
		clear(c.sets) // stale
		c.rackLost = true
		c.operating = false // Server.watch does the rest
		select {
		case c.gone <- struct{}{}:
		default:
		}
	}
	c.known, c.state = true, state
	for _, u := range updates {
		if panel.Hidden(src.kinds[u.Panel], u.Object) {
			continue
		}
		if v, ok := u.Value.(float64); ok && (math.IsNaN(v) || math.IsInf(v, 0)) {
			continue // JSON cannot hold these
		}
		c.sets[key{u.Panel, u.Object}] = u.Value
	}
	c.signal()
}

// hasConsole reports whether the console is there, as far as this browser knows.
func (c *client) hasConsole() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known && c.state.Rack
}

// setOperator tells the browser who operates, with a notice if there is one.
func (c *client) setOperator(operating, busy bool, notice string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.operating != operating || c.busy != busy {
		c.operating, c.busy, c.notice, c.statusDue = operating, busy, notice, true
		c.signal()
	}
}

// setMe tells the browser who is looking, when that is news.
func (c *client) setMe(me meMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.me != me {
		c.me, c.meDue = me, true
		c.signal()
	}
}

// setPeople tells the browser who has the page open, when that is news.
func (c *client) setPeople(people []visitor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Equal(c.people, people) {
		c.people, c.peopleDue = people, true
		c.signal()
	}
}

// setTouch tells the browser what somebody else does with a control.
func (c *client) setTouch(k key, t touch) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.touches[k] = t
	c.signal()
}

// answer sends the notice, or the status when a request to operate was granted.
func (c *client) answer(notice string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if notice == "" {
		c.statusDue = true
	} else {
		c.notice = notice
	}
	c.signal()
}

func (c *client) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// take returns everything the browser has to hear and forgets it.
func (c *client) take() []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var messages []any
	if c.meDue {
		messages = append(messages, c.me)
		c.meDue = false
	}
	if c.peopleDue { // before the panels: the page fits them under the bar
		messages = append(messages, peopleMessage{"people", c.people})
		c.peopleDue = false
	}
	if c.helloDue {
		messages = append(messages, c.source.hello...)
		c.helloDue = false
	}
	if !c.known {
		return messages
	}
	if c.statusDue {
		status := statusMessage{"status", c.state.Rack, c.operating, c.busy, c.state.Problem}
		if c.rackLost && status.Rack { // gone and back within one frame: old values are stale
			gone := status
			gone.Rack = false
			messages = append(messages, gone)
		}
		messages = append(messages, status)
	}
	if c.notice != "" {
		messages = append(messages, noticeMessage{"notice", c.notice})
	}
	for k, v := range c.sets {
		messages = append(messages, valueMessage{"set", k.panel, k.object, v})
	}
	for k, t := range c.touches {
		messages = append(messages, touchMessage{"touch", k.panel, k.object, t.held, t.name})
	}
	clear(c.sets)
	clear(c.touches)
	c.statusDue, c.rackLost, c.notice = false, false, ""
	return messages
}
