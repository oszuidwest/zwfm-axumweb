// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"time"
)

// attempts counts wrong passwords from one host.
type attempts struct {
	count int
	next  time.Time // no new attempt before this moment
}

// isCard reports whether an object belongs to the card reader of the monitor
// panel. Those hold a name and a password and are never forwarded or logged.
func isCard(kind string, object uint16) bool {
	return kind == "monitor" && object >= 1086 && object <= 1088
}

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
	return true
}

func (s *Server) leave(c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clients, c)
	c.unsubscribe()
	if s.operator == c {
		s.setOperator(nil, "")
	}
}

// operate handles a request to start or stop operating.
func (s *Server) operate(c *client, m request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on, _ := m.V.(bool); on {
		c.answer(s.claim(c, m.Password, m.Takeover))
	} else if s.operator == c {
		s.setOperator(nil, "")
	}
}

// claim makes c the operator or returns the code that says why not. s.mu is held.
func (s *Server) claim(c *client, password string, takeover bool) string {
	if s.password == "" {
		return "no-password"
	}
	if !c.hasConsole() {
		return "no-console"
	}
	if s.operator == c {
		return ""
	}
	a := s.wrong[c.host]
	if time.Until(a.next) > 0 {
		return "too-soon"
	}
	got, want := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(s.password))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		a.next = time.Now().Add(s.wrongWait << min(a.count, 5)) // 1 to 32 seconds
		a.count++
		s.wrong[c.host] = a
		s.log.Warn("wrong password", "browser", c.addr, "attempt", a.count)
		return "wrong-password"
	}
	delete(s.wrong, c.host)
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
	for c := range s.clients {
		text := ""
		if c == old {
			text = notice
		}
		c.setOperator(c == next, next != nil && c != next, text)
	}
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
	if !ok || kind == "" || isCard(kind, m.O) { // no numbers here: it may be the card reader
		s.log.Warn("invalid operation ignored", "browser", c.addr)
		return
	}
	if s.operator != c {
		s.log.Warn("operation in view mode ignored", "browser", c.addr, "panel", m.N, "object", m.O)
		return
	}
	c.last = time.Now()
	c.idle.Reset(s.idleAfter)
	if k := (key{m.N, m.O}); isButton(kind, m.O) {
		_, held := c.pressed[k]
		if value == 0 {
			delete(c.pressed, k)
		} else {
			c.pressed[k] = c.last
		}
		if held && value != 0 {
			return // only a repeat
		}
	}
	if err := s.source.surface.Sensor(m.N, m.O, value); err != nil {
		s.log.Warn("operation not sent", "panel", m.N, "object", m.O, "error", err)
	}
}
