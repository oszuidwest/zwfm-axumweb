// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

// isButton reports whether value 1 means pressed. For a fader or encoder it
// is just a position or a step.
func isButton(kind string, object uint16) bool {
	switch kind {
	case "fader": // switches of encoders, other switches, fader touch
		return object >= 1036 && object <= 1071 || object >= 1108 && object <= 1111
	case "monitor": // switches, encoder switch, jumper
		return object >= 1024 && object <= 1077 || object == 1079 || object == 1085
	}
	return false
}

// join adds a browser, always in view mode. It fails when the server is closing.
func (s *Server) join(c *client) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.handlers.Add(1)
	s.clients[c] = struct{}{}
	c.busy = s.operator != nil
	c.follow(s.source)
	if s.operator != nil {
		for k := range s.operator.pressed {
			c.setTouch(k, touch{true, s.operator.user.Name})
		}
	}
	s.tellPeople()
	return true
}

func (s *Server) leave(c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	c.unsubscribe()
	if s.operator == c {
		s.setOperator(nil, "")
	} else {
		s.tellPeople()
	}
}

// tellPeople tells every browser who has the page open. A person with more than one
// browser is in the list once. s.mu is held.
func (s *Server) tellPeople() {
	users := map[string]access.User{}
	for c := range s.clients {
		users[c.user.ID] = c.user
	}
	list := slices.SortedFunc(maps.Values(users), func(a, b access.User) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	for c := range s.clients {
		people := make([]visitor, len(list))
		for i, u := range list {
			people[i] = visitor{u.Name, s.operator != nil && s.operator.user.ID == u.ID, u.ID == c.user.ID}
		}
		c.setPeople(people)
	}
}

// showTouch tells the other browsers which control the operator holds or has just used.
// s.mu is held.
func (s *Server) showTouch(k key, held bool) {
	for c := range s.clients {
		if c != s.operator {
			c.setTouch(k, touch{held, s.operator.user.Name})
		}
	}
}

// operate handles a request to start or stop operating.
func (s *Server) operate(c *client, m request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on, _ := m.V.(bool); on {
		c.answer(s.claim(c, m.Takeover))
	} else if s.operator == c {
		s.setOperator(nil, "")
	}
}

// claim makes c the operator or returns the code that says why not. s.mu is held.
func (s *Server) claim(c *client, takeover bool) string {
	if user, ok := s.gate.Check(c.token); !ok || !user.Role.MayOperate() {
		return "no-right"
	}
	if !c.hasConsole() {
		return "no-console"
	}
	if s.operator == c {
		return ""
	}
	if s.operator != nil && !takeover {
		return "busy"
	}
	s.setOperator(c, "taken-over")
	return ""
}

// setOperator hands control to next, or to nobody when next is nil. First it
// releases what the current operator still presses, who gets the notice. s.mu is
// held.
func (s *Server) setOperator(next *client, notice string) {
	old := s.operator
	if old != nil {
		old.idle.Stop()
		for k := range old.pressed {
			// When the console is away, the bridge releases the button later.
			if err := s.source.surface.Sensor(k.panel, k.object, 0); err != nil {
				s.log.Warn("button not released", "panel", k.panel, "object", k.object, "error", err)
			}
			s.showTouch(k, false)
		}
		clear(old.pressed)
		s.log.Info("operating stopped", "browser", old.addr)
	}
	s.operator = next
	if next != nil {
		next.last = time.Now()
		next.idle = time.AfterFunc(s.idleAfter, func() { s.expire(next) })
		s.log.Info("operating started", "browser", next.addr)
	}
	s.tellPeople() // first, because the page puts the name in the notice
	for c := range s.clients {
		text := ""
		if c == old {
			text = notice
		}
		c.setOperator(c == next, next != nil && c != next, text)
	}
}

// recheck looks again at what the user may do, and tells the page when that, the name
// or the station changed. Operating ends without the right to. It returns false when the
// user may not even watch: logged out, blocked or too long ago.
func (s *Server) recheck(c *client) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.gate.Check(c.token)
	if s.operator == c && (!ok || !user.Role.MayOperate()) {
		s.setOperator(nil, "no-right")
	}
	if ok {
		c.setMe(s.who(user))
		if c.user.Name != user.Name {
			c.user = user
			s.tellPeople()
		}
	}
	return ok
}

// watch ends operating when the console drops out, so that nobody operates by
// surprise when it is back, and when a held button gets no more repeats: then the
// page hangs or is gone. The first is not done in client.update, because that must
// not take s.mu.
func (s *Server) watch(ctx context.Context, c *client) {
	tick := time.NewTicker(s.holdWait / 10)
	defer tick.Stop()
	for {
		gone := false
		select {
		case <-ctx.Done():
			return
		case <-c.gone:
			gone = true
		case <-tick.C:
		}
		s.mu.Lock()
		for _, last := range c.pressed {
			gone = gone || time.Since(last) >= s.holdWait
		}
		if gone && s.operator == c {
			s.setOperator(nil, "")
		}
		s.mu.Unlock()
	}
}

// expire ends operating after a period without operations. The repeats of a held
// button are operations too.
func (s *Server) expire(c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Something may have changed while this waited for the lock.
	if s.operator == c && time.Since(c.last) >= s.idleAfter {
		s.setOperator(nil, "idle")
	}
}

// sensor passes an operation to the console.
func (s *Server) sensor(c *client, m request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind := s.source.kinds[m.N]
	value, ok := m.V.(float64)
	if !ok || kind == "" || panel.Hidden(kind, m.O) { // no numbers here: it may be the card reader
		s.log.Warn("invalid operation ignored", "browser", c.addr)
		return
	}
	if s.operator != c {
		s.log.Warn("operation in view mode ignored", "browser", c.addr, "panel", m.N, "object", m.O)
		return
	}
	c.last = time.Now()
	c.idle.Reset(s.idleAfter)
	k, held := key{m.N, m.O}, isButton(kind, m.O) && value != 0
	_, repeat := c.pressed[k]
	if held {
		c.pressed[k] = c.last
		if repeat {
			return
		}
	} else {
		delete(c.pressed, k)
	}
	if err := s.source.surface.Sensor(m.N, m.O, value); err != nil {
		s.log.Warn("operation not sent", "panel", m.N, "object", m.O, "error", err)
		return
	}
	if kind != "fader" || m.O < 1104 || m.O > 1107 { // a fader shows by its touch; more messages would delay its movements
		s.showTouch(k, held)
	}
}
