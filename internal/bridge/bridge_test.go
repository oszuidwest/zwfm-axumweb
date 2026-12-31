// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

var (
	fader1   = mambanet.Identity{Manufacturer: 1, Product: 1000, Unique: 31}
	monitor1 = mambanet.Identity{Manufacturer: 1, Product: 1002, Unique: 32}
)

func position(v uint32) mambanet.Value { return mambanet.UintValue(v, 2) }

func TestConnect(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	if !s.viewer.has(Update{1, 1104, 512.0}) {
		t.Error("the fader position is missing")
	}
	c.set(1000, 1104, position(300))
	eventually(t, "a change arrives", func() bool { return s.viewer.has(Update{1, 1104, 300.0}) })

	late := &viewer{}
	defer s.Subscribe(late.receive)()
	eventually(t, "a later subscriber gets everything", func() bool {
		return late.has(Update{1, 1024, "Mod 1"}, Update{1, 1104, 300.0}, Update{2, 1080, 65.0})
	})
	time.Sleep(3 * tickEvery)
	s.stop()

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.operations)+len(c.ignored) != 0 {
		t.Errorf("sent without anyone operating: %v %v", c.operations, c.ignored)
	}
	first := map[mambanet.Identity]mambanet.AddressMessage{}
	for _, a := range c.announced {
		if _, seen := first[a.Identity]; !seen {
			first[a.Identity] = a
		}
	}
	if len(first) != 3 {
		t.Errorf("announced %v, want the parent and the two panels that are set up", first)
	}
	for _, id := range []mambanet.Identity{parentIdentity, fader1, monitor1} {
		if a, ok := first[id]; !ok || a != (mambanet.AddressMessage{Identity: id}) {
			t.Errorf("first announcement of %v: %+v, want invalid without address", id, a)
		}
	}
}

func TestCardDataStaysInside(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	c.set(1002, 1088, mambanet.Value{Type: mambanet.Octets, Data: []byte("secret-pass")})
	c.set(1002, 1024, mambanet.StateValue(1, 1)) // comes after it
	eventually(t, "the next value arrives", func() bool { return s.viewer.has(Update{2, 1024, 1.0}) })
	for _, object := range []uint16{1086, 1087, 1088} {
		if err := s.Sensor(2, object, 1); err == nil {
			t.Errorf("object %d could be operated", object)
		}
	}
	s.stop()
	s.viewer.mu.Lock()
	defer s.viewer.mu.Unlock()
	for u := range s.viewer.values {
		if u.Panel == 2 && u.Object >= 1086 {
			t.Errorf("subscriber got %v", u)
		}
	}
	if log := s.log.String(); !strings.Contains(log, "in contact") || strings.Contains(log, "secret") {
		t.Errorf("log:\n%s", log)
	}
}

func TestStateAfterReconnecting(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	c.set(1000, 1105, position(9))
	eventually(t, "the second fader shows", func() bool { return s.viewer.has(Update{1, 1105, 9.0}) })
	operate(t, s, 1, 1104, 700)
	eventually(t, "the console gets the position", func() bool { ops, _ := c.received(); return len(ops) == 1 })

	c.drop()
	eventually(t, "the viewer sees the loss", func() bool {
		return s.viewer.now() == State{Problem: problemNoConnection}
	})
	if err := s.Sensor(1, 1104, 5); err == nil {
		t.Error("operating worked without a console")
	}
	late := &viewer{}
	defer s.Subscribe(late.receive)()
	c.set(1000, 1104, position(100)) // moved on the console in the meantime
	c.mu.Lock()
	delete(c.values[1000], 1105) // and this one has no function any more
	c.mu.Unlock()
	c.comeBack()
	s.ready(t)
	eventually(t, "the new position arrives", func() bool { return s.viewer.has(Update{1, 1104, 100.0}) })
	if s.viewer.has(Update{1, 1105, 9.0}) || late.has(Update{1, 1105, 9.0}) {
		t.Error("a value from before the loss is still shown")
	}
	if s.viewer.now().Problem != "" {
		t.Errorf("problem %q after reconnecting", s.viewer.now().Problem)
	}
	time.Sleep(3 * tickEvery)
	if ops, ignored := c.received(); len(ops) != 1 || len(ignored) != 0 {
		t.Errorf("sent a value by itself: %v %v", ops, ignored)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if a := c.announced[0]; a.Services != 0 || a.Address != 0 {
		t.Errorf("first announcement after reconnecting is %+v, want invalid", a)
	}
}

func TestNoAddress(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	c.mu.Lock()
	c.noAddress = true
	c.mu.Unlock()
	const limit = 300 * time.Millisecond
	begin := time.Now()
	s := connect(t, c, func(b *Bridge) { b.limits.address = limit })
	noAddress := func() bool { return s.viewer.now() == State{Problem: problemNoAddress} }
	warnings := func() int { return strings.Count(s.log.String(), "gives the panels no address") }
	eventually(t, "the problem shows", noAddress)
	if took := time.Since(begin); took < limit {
		t.Errorf("problem after %v, want at least %v", took, limit)
	}
	c.drop()
	eventually(t, "the loss shows", func() bool { return s.viewer.now() == State{Problem: problemNoConnection} })
	c.comeBack()
	eventually(t, "the problem shows again", noAddress)
	if n := warnings(); n != 1 {
		t.Errorf("%d warnings in one outage, want 1", n)
	}

	c.mu.Lock()
	c.noAddress = false
	c.mu.Unlock()
	s.ready(t)
	if p := s.viewer.now().Problem; p != "" {
		t.Errorf("problem %q with addresses", p)
	}
	c.mu.Lock()
	c.noAddress = true
	c.mu.Unlock()
	c.drop()
	eventually(t, "the bridge notices", func() bool { return !s.viewer.now().Rack })
	c.comeBack()
	eventually(t, "the problem shows in the next outage", noAddress)
	if n := warnings(); n != 2 {
		t.Errorf("%d warnings in two outages, want 2", n)
	}
}

// A console that is starting can be silent for a while. The time without an address
// counts from its first message, not from the start of the connection.
func TestNoAddressCountsFromContact(t *testing.T) {
	t.Parallel()
	b := unconnected(t)
	start := time.Now()
	b.connected, b.heard, b.asking = true, start, start
	const contact = 8
	for second := range 30 {
		now := start.Add(time.Duration(second) * time.Second)
		if second == contact {
			b.handle(announcement(mambanet.Identity{Manufacturer: 1, Product: 13, Unique: 1}, mambanet.ServiceValid), now)
		}
		if err := b.tick(now); err != nil {
			t.Fatal(err)
		}
		if b.state.Problem == problemNoAddress {
			if want := contact + 15; second != want {
				t.Errorf("no address after %d seconds, want %d", second, want)
			}
			return
		}
	}
	t.Error("never noticed")
}

// While we asked for addresses the gateway did not send the announcements of the engine, so
// the last one is old when the last panel gets its address.
func TestSilenceCountsFromAddress(t *testing.T) {
	t.Parallel()
	b := unconnected(t)
	start := time.Now()
	b.connected, b.contact, b.heard, b.asking, b.engine = true, true, start, start, start
	at := func(second int) time.Time { return start.Add(time.Duration(second) * time.Second) }
	if err := b.tick(at(5)); err != nil { // no addresses yet
		t.Fatal(err)
	}
	for _, n := range b.nodes {
		if _, err := n.Handle(assignment(n.Identity, 8), at(5)); err != nil {
			t.Fatal(err)
		}
		n.ready = true
	}
	for second, quiet := range map[int]bool{6: false, 8: false} {
		if err := b.tick(at(second)); err != nil || b.quiet != quiet {
			t.Errorf("%d seconds: quiet %v, want %v (%v)", second, b.quiet, quiet, err)
		}
	}
	b.heard = at(9)
	if err := b.tick(at(10)); err != nil || !b.quiet {
		t.Errorf("silence not noticed after the addresses (%v)", err)
	}
}

// The address server takes an address back when another node has it.
func TestWithdrawnAddress(t *testing.T) {
	t.Parallel()
	b := unconnected(t)
	now := time.Now()
	b.connected, b.heard, b.asking = true, now, now
	for i, n := range b.nodes {
		b.handle(assignment(n.Identity, uint32(8+i)), now)
		n.ready = true
	}
	b.refresh()
	if err := b.Sensor(1, 1060, 1); err != nil {
		t.Fatal(err)
	}
	b.handle(broadcast(1, mambanet.AddressMessage{Identity: fader1, Action: mambanet.AddressAssign}), now)
	if err := b.Sensor(1, 1060, 0); err == nil || b.state.Rack {
		t.Errorf("still operating without an address: %+v", b.state)
	}
	b.handle(assignment(fader1, 9), now)
	if b.nodes[0].ready {
		t.Error("ready before the console loaded the panel again")
	}
}

// The engine takes the answer to a question about a sensor for an operation, so it never gets
// a value, also not after that sensor was operated. A value that does not fit is refused.
func TestNoSensorValueOnRequest(t *testing.T) {
	t.Parallel()
	b := unconnected(t)
	monitor := b.nodes[slices.IndexFunc(b.nodes, func(n *node) bool { return n.Identity == monitor1 })]
	const knob, button = 1081, 1024
	if _, err := monitor.operation(knob, 700); err == nil {
		t.Error("operated without an address")
	}
	if _, err := monitor.Handle(assignment(monitor1, 8), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := monitor.operation(knob, 700); err != nil {
		t.Fatal(err)
	}
	ask, err := mambanet.ObjectMessage{Number: knob, Action: mambanet.GetSensor}.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	out, err := monitor.Handle(mambanet.Message{To: 8, From: engineAddress, ID: 9, Type: mambanet.TypeObject, Data: ask}, time.Now())
	if err != nil || len(out) != 1 || !out[0].Ack || out[0].ID != 9 {
		t.Fatalf("not acknowledged: %+v (%v)", out, err)
	}
	if o, err := mambanet.ParseObject(out[0].Data); err != nil || o.Type != mambanet.Error {
		t.Errorf("answered with %+v, want an error (%v)", o, err)
	}
	for _, tt := range []struct {
		object uint16
		value  int
	}{{knob, 1024}, {knob, -1}, {button, 2}, {button, 257}, {1080, 1}, {14, 1}, {1089, 1}} {
		if m, err := monitor.operation(tt.object, tt.value); err == nil {
			t.Errorf("object %d takes %d: %+v", tt.object, tt.value, m)
		}
	}
}

// The first request can make the gateway forget us, and then only the second one ends the
// silence of the engine.
func TestAsksAgainWhileEngineIsSilent(t *testing.T) {
	t.Parallel()
	b := unconnected(t)
	start := time.Now()
	b.connected, b.heard, b.asking = true, start, start
	b.handle(announcement(mambanet.Identity{Manufacturer: 1, Product: 13, Unique: 1}, mambanet.ServiceValid|mambanet.ServiceEngine), start)
	for second := range 9 {
		if err := b.tick(start.Add(time.Duration(second) * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := len(b.out), 2*len(b.all()); got != want {
		t.Errorf("%d requests in 9 seconds, want %d", got, want)
	}
}

func TestLoading(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	c.mu.Lock()
	c.notLoading[1000], c.notLoading[1002] = true, true
	c.mu.Unlock()
	s := connect(t, c, nil)
	eventually(t, "the panels have an address", func() bool { return s.viewer.now() == State{Problem: problemLoading} })
	time.Sleep(3 * tickEvery)
	if got := s.viewer.now(); got != (State{Problem: problemLoading}) {
		t.Errorf("state %+v while nothing is loaded", got)
	}
	if err := s.Sensor(1, 1104, 5); err == nil {
		t.Error("operating worked before a panel was loaded")
	}

	c.load(1000) // the monitor panel never gets a value
	eventually(t, "one panel is enough", func() bool {
		return s.viewer.now() == State{Rack: true} && s.viewer.has(Update{1, 1024, "Mod 1"}, Update{1, 1104, 512.0})
	})
	operate(t, s, 1, 1104, 5)
	if err := s.Sensor(2, 1024, 1); err == nil {
		t.Error("operating worked on the panel that is not loaded")
	}

	c.load(1002)
	eventually(t, "the other panel works later", func() bool {
		return s.viewer.has(Update{2, 1080, 65.0}) && s.Sensor(2, 1024, 1) == nil
	})
	s.viewer.mu.Lock()
	defer s.viewer.mu.Unlock()
	first := slices.Index(s.viewer.states, State{Rack: true})
	if slices.ContainsFunc(s.viewer.states[first:], func(got State) bool { return got != State{Rack: true} }) {
		t.Errorf("state changed again after the first panel: %v", s.viewer.states)
	}
}

// The original engine stores the result of strcmp for some buttons.
func TestLampIsOnForEveryValueButZero(t *testing.T) {
	t.Parallel()
	const lamp, color = 1056, 1112
	c := newConsole(t)
	c.mu.Lock()
	c.values[1000][lamp] = mambanet.StateValue(14, 1)
	c.mu.Unlock()
	s := connect(t, c, nil)
	s.ready(t)
	eventually(t, "14 is on", func() bool { return s.viewer.has(Update{1, lamp, 1.0}) })
	for _, tt := range []struct {
		object, value uint16
		want          float64
	}{{lamp, 0, 0}, {lamp, 242, 1}, {lamp, 0, 0}, {lamp, 1, 1}, {color, 3, 3}, {color, 0, 0}} {
		c.set(1000, tt.object, mambanet.StateValue(uint32(tt.value), 1))
		eventually(t, fmt.Sprintf("object %d: %d becomes %v", tt.object, tt.value, tt.want), func() bool {
			return s.viewer.has(Update{1, tt.object, tt.want})
		})
	}
}

// A button is still pressed when the connection goes. The value the console sends for
// that button after reconnecting decides whether it may be released.
func TestReleaseAfterLostConnection(t *testing.T) {
	t.Parallel()
	const button, limit, none = 1044, 400 * time.Millisecond, -1
	for _, tt := range []struct {
		name     string
		loading  int           // value while the panel is loaded
		later    int           // value after that
		after    time.Duration // when later comes
		released bool
	}{
		{"still on", 1, none, 0, true},
		{"on with another value", 14, none, 0, true},
		{"off, the engine has restarted", 0, none, 0, false},
		{"off, and on again later", 0, 1, 0, false},
		{"on, but the value comes later", none, 1, limit / 4, true},
		{"no value", none, none, 0, false},
		{"value comes too late", none, 1, 2 * limit, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newConsole(t)
			s := connect(t, c, func(b *Bridge) { b.limits.release = limit })
			s.ready(t)
			operate(t, s, 1, 1040, 1)
			operate(t, s, 1, 1040, 0)
			operate(t, s, 1, button, 1)
			eventually(t, "the console gets the buttons", func() bool { ops, _ := c.received(); return len(ops) == 3 })
			if s.Pending() {
				t.Error("pending while the connection is there")
			}
			c.drop()
			eventually(t, "the bridge notices", func() bool { return !s.viewer.now().Rack })
			if !s.Pending() {
				t.Error("not pending after the loss")
			}
			c.mu.Lock()
			c.values[1000][1040] = mambanet.StateValue(1, 1) // another button that is on
			if tt.loading != none {
				c.values[1000][button] = mambanet.StateValue(uint32(tt.loading), 1)
			}
			c.mu.Unlock()
			c.comeBack()
			s.ready(t)
			operate(t, s, 1, button, 0) // the web side releases as well
			if tt.later != none {
				time.Sleep(tt.after)
				if ops, _ := c.received(); len(ops) != 3 {
					t.Errorf("console got %v before it sent a value for the button", ops[3:])
				}
				c.set(1000, button, mambanet.StateValue(uint32(tt.later), 1))
			}
			time.Sleep(limit + 3*tickEvery)

			ops, ignored := c.received()
			if len(ignored) != 0 {
				t.Errorf("sent before the engine had loaded the panel, so lost: %v", ignored)
			}
			var got []int
			for _, o := range ops[3:] {
				if o.object != button {
					t.Errorf("object %d operated", o.object)
				}
				got = append(got, o.value)
			}
			var want []int
			if tt.released {
				want = []int{0}
			}
			if !slices.Equal(got, want) {
				t.Errorf("console got %v for the button, want %v", got, want)
			}
			if s.Pending() {
				t.Error("still pending")
			}
		})
	}
}

// After a short silence the engine can repeat an old message before it has loaded the
// panel. It ignores a release at that moment, and a second one could switch the button on.
func TestOldMessageBeforeLoading(t *testing.T) {
	t.Parallel()
	const button = 1044
	b := unconnected(t)
	start := time.Now()
	b.connected, b.missing = true, start.Add(-time.Minute)
	for i, n := range b.nodes {
		b.handle(assignment(n.Identity, uint32(8+i)), b.missing)
	}
	n := b.nodes[0]
	n.pressed[button] = press{}
	// The console takes the address and gives it back before the next tick.
	b.handle(broadcast(1, mambanet.AddressMessage{Identity: n.Identity, Action: mambanet.AddressAssign}), start)
	b.handle(assignment(n.Identity, 8), start)
	release, err := n.operation(button, 0)
	if err != nil {
		t.Fatal(err)
	}
	on := (&console{t: t}).object(&fakeNode{address: 8}, button, mambanet.SetActuator, mambanet.StateValue(1, 1))
	for _, step := range []struct {
		name  string
		after time.Duration
		heard bool
		want  int
	}{
		{"old message", time.Second, true, 0},
		{"silent again", 3 * time.Second, false, 0},
		{"loaded", 3 * time.Second, true, 1},
		{"later", 4 * time.Second, true, 0},
	} {
		now := start.Add(step.after)
		if step.heard {
			b.handle(on, now)
		}
		if err := b.tick(now); err != nil {
			t.Fatal(err)
		}
		releases := 0
		for _, m := range b.outgoing() {
			if slices.Equal(m.Data, release.Data) {
				releases++
			}
		}
		if releases != step.want {
			t.Errorf("%s: %d releases, want %d", step.name, releases, step.want)
		}
	}
}

// A release is sent again only when the engine did not confirm it, and the button is
// still on when the console has been back long enough to have sent its value.
func TestLostRelease(t *testing.T) {
	t.Parallel()
	const button = 1044
	c := &console{t: t}
	lamp := func(v uint32) mambanet.Message {
		return c.object(&fakeNode{address: 8}, button, mambanet.SetActuator, mambanet.StateValue(v, 1))
	}
	confirmation := func(address uint32) mambanet.Message {
		m := c.object(&fakeNode{address: address}, button, mambanet.SensorResponse, mambanet.StateValue(0, 1))
		m.ID, m.Ack = button, true
		return m
	}
	other := c.object(&fakeNode{address: 9}, button, mambanet.SetActuator, mambanet.StateValue(1, 1))
	type step struct {
		after   time.Duration // the release
		message mambanet.Message
	}
	for _, tt := range []struct {
		name   string
		before uint32 // value of the button
		held   time.Duration
		steps  []step
		want   int // releases after the first one
	}{
		{"confirmed", 0, time.Second, []step{{90 * time.Millisecond, confirmation(8)}, {time.Second, lamp(1)}, {4 * time.Second, lamp(1)}}, 0},
		{"another panel confirmed", 0, time.Second, []step{{90 * time.Millisecond, confirmation(9)}, {time.Second, other}, {4 * time.Second, other}}, 1},
		{"still on", 0, time.Second, []step{{time.Second, other}, {4 * time.Second, other}}, 1},
		{"the value of the press comes late", 0, time.Second, []step{{40 * time.Millisecond, lamp(0)}, {time.Second, lamp(1)}, {4 * time.Second, other}}, 0},
		{"only the confirmation is lost", 0, time.Second, []step{{time.Second, other}, {1900 * time.Millisecond, lamp(0)}, {4 * time.Second, other}}, 0},
		{"off, and on again on the console", 0, time.Second, []step{{time.Second, lamp(0)}, {2 * time.Second, lamp(1)}, {4 * time.Second, other}}, 0},
		{"not back long enough", 0, time.Second, []step{{time.Second, other}, {2900 * time.Millisecond, other}}, 0},
		{"silent again", 0, time.Second, []step{{time.Second, other}, {1100 * time.Millisecond, other}, {4 * time.Second, mambanet.Message{}}}, 0},
		{"short press", 0, 700 * time.Millisecond, []step{{time.Second, other}, {4 * time.Second, other}}, 0},
		{"was on already", 1, time.Second, []step{{time.Second, other}, {4 * time.Second, other}}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := unconnected(t)
			start := time.Now()
			b.connected = true
			for i, n := range b.nodes {
				b.handle(assignment(n.Identity, uint32(8+i)), start)
			}
			b.handle(lamp(tt.before), start)
			s := &session{Bridge: b}
			operate(t, s, 1, button, 1)
			if p := b.nodes[0].pressed[button]; p.off != (tt.before == 0) {
				t.Errorf("off before the press is %v", p.off)
			}
			b.handle(lamp(1), start)
			b.nodes[0].pressed[button] = press{time.Now().Add(-tt.held), tt.before == 0}
			operate(t, s, 1, button, 0)
			start = time.Now()
			releases := func() int {
				count := 0
				for _, m := range b.outgoing() {
					if o, err := mambanet.ParseObject(m.Data); err == nil && o.Action == mambanet.SensorChanged && o.Number == button && o.Data[0] == 0 {
						count++
					}
				}
				return count
			}
			if n := releases(); n != 1 {
				t.Fatalf("%d releases, want 1", n)
			}
			for _, step := range tt.steps {
				if now := start.Add(step.after); step.message.Data != nil {
					b.handle(step.message, now)
				}
				if err := b.tick(start.Add(step.after)); err != nil {
					t.Fatal(err)
				}
			}
			if n := releases(); n != tt.want {
				t.Errorf("%d more releases, want %d", n, tt.want)
			}
		})
	}
}

// A panel that lost its functions is never loaded, so the held button never gets a value.
func TestHeldButtonIsForgotten(t *testing.T) {
	t.Parallel()
	for name, notLoading := range map[string]map[uint16]bool{
		"other panel works": {1000: true},
		"no panel works":    {1000: true, 1002: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const limit = 400 * time.Millisecond
			c := newConsole(t)
			s := connect(t, c, func(b *Bridge) { b.limits.release = limit })
			s.ready(t)
			operate(t, s, 1, 1044, 1)
			eventually(t, "the console gets the press", func() bool { ops, _ := c.received(); return len(ops) == 1 })
			c.drop()
			eventually(t, "the bridge notices", func() bool { return !s.viewer.now().Rack })
			time.Sleep(2 * limit) // time without the console does not count
			if !s.Pending() {
				t.Error("forgotten before the console was back")
			}
			c.mu.Lock()
			c.notLoading = maps.Clone(notLoading)
			c.values[1000][1044] = mambanet.StateValue(1, 1)
			c.mu.Unlock()
			c.comeBack()
			eventually(t, "the press is forgotten", func() bool { return !s.Pending() })
			c.load(1000)
			eventually(t, "the lamp shows", func() bool { return s.viewer.has(Update{1, 1044, 1.0}) })
			time.Sleep(2 * tickEvery)
			if ops, _ := c.received(); len(ops) != 1 {
				t.Errorf("console got %v after the press was forgotten", ops[1:])
			}
		})
	}
}

// A new press of the same button takes over from the old one.
func TestPressAgainAfterLostConnection(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	operate(t, s, 1, 1044, 1)
	eventually(t, "the console gets the press", func() bool { ops, _ := c.received(); return len(ops) == 1 })
	c.drop()
	eventually(t, "the bridge notices", func() bool { return !s.viewer.now().Rack })
	c.comeBack()
	s.ready(t)
	operate(t, s, 1, 1044, 1)
	c.set(1000, 1044, mambanet.StateValue(1, 1))
	eventually(t, "the lamp goes on", func() bool { return s.viewer.has(Update{1, 1044, 1.0}) })
	time.Sleep(2 * tickEvery)
	if ops, _ := c.received(); len(ops) != 2 || ops[1].value != 1 {
		t.Errorf("console got %v, want two presses and no release", ops)
	}
	operate(t, s, 1, 1044, 0)
	eventually(t, "the release arrives", func() bool { ops, _ := c.received(); return len(ops) == 3 && ops[2].value == 0 })
}

func TestFaderRate(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	start := time.Now()
	last := 0
	for time.Since(start) < time.Second {
		last++
		operate(t, s, 1, 1104, float64(last))
		operate(t, s, 1, 1105, float64(last))
		time.Sleep(time.Millisecond)
	}
	eventually(t, "the last position arrives on both faders", func() bool {
		ops, _ := c.received()
		return len(ops) > 1 && ops[len(ops)-1].value == last && ops[len(ops)-2].value == last
	})
	ops, _ := c.received()
	var positions []int
	for _, o := range ops {
		if o.object == 1104 {
			positions = append(positions, o.value)
		}
	}
	took := ops[len(ops)-1].at.Sub(ops[0].at)
	if most := int(took/tickEvery) + 2; len(positions) > most {
		t.Errorf("%d positions in %v, want at most %d", len(positions), took, most)
	}
	if len(positions) < 10 {
		t.Errorf("only %d positions in %v", len(positions), took)
	}
	if !slices.IsSorted(positions) || len(slices.Compact(slices.Clone(positions))) != len(positions) {
		t.Errorf("positions out of order or repeated: %v", positions)
	}
}

func TestStepsAndButtonsAllArriveInOrder(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	var want []int
	for i := range 60 {
		step := 1 - 2*(i%2) // +1 and -1, which would cancel out when added up
		operate(t, s, 1, 1032, float64(step))
		operate(t, s, 1, 1040, float64(1-i%2))
		want = append(want, step, 1-i%2)
	}
	eventually(t, "everything arrives", func() bool { ops, _ := c.received(); return len(ops) >= len(want) })
	ops, _ := c.received()
	var got []int
	for _, o := range ops {
		got = append(got, o.value)
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestOtherProgram(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, func(b *Bridge) { b.limits.program = time.Second })
	s.ready(t)
	operate(t, s, 1, 1040, 1)
	c.mu.Lock()
	c.send(announcement(mambanet.Identity{Manufacturer: 1, Product: 1000, Unique: 99}, mambanet.ServiceValid))
	c.mu.Unlock()
	time.Sleep(2 * tickEvery)
	if p := s.viewer.now().Problem; p != "" {
		t.Fatalf("problem %q because of a stranger", p)
	}
	c.mu.Lock()
	c.send(announcement(fader1, mambanet.ServiceValid))
	c.mu.Unlock()
	eventually(t, "the problem shows", func() bool {
		return s.viewer.now() == State{Problem: problemOtherProgram}
	})
	if err := s.Sensor(1, 1104, 5); err == nil {
		t.Error("operating still works")
	}
	eventually(t, "the pressed button is released", func() bool {
		ops, _ := c.received()
		return len(ops) == 2 && ops[1].object == 1040 && ops[1].value == 0
	})
	if s.viewer.now().Problem == "" {
		t.Error("the button was released only after the other program had gone")
	}
	c.mu.Lock()
	c.values[1000][1104] = position(77) // the other program got this one
	c.mu.Unlock()
	eventually(t, "it works again after the other program stopped", func() bool {
		return s.viewer.now() == State{Rack: true} && s.viewer.has(Update{1, 1104, 77.0}) && s.Sensor(1, 1104, 5) == nil
	})
}

// The bridge must come back although the address server ignores the first request,
// and without asking often: each request is a write in the console's database.
func TestAddressServerIgnoresQuickRequests(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	c.mu.Lock()
	c.strict = 5 * time.Second
	c.mu.Unlock()
	s := connect(t, c, nil)
	s.ready(t)
	c.drop()
	eventually(t, "the bridge notices", func() bool { return !s.viewer.now().Rack })
	c.comeBack()
	start := time.Now()
	s.ready(t)
	if took := time.Since(start); took < 4*time.Second || took > 8*time.Second {
		t.Errorf("back after %v, want about 6 seconds", took)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	requests := 0
	for _, a := range c.announced {
		if a.Identity == fader1 && a.Services == 0 {
			requests++
		}
	}
	if requests != 2 {
		t.Errorf("%d address requests, want 2", requests)
	}
}

func TestReleaseAtStop(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	operate(t, s, 1, 1040, 1)
	s.stop()
	eventually(t, "the button is released", func() bool { ops, _ := c.received(); return len(ops) == 2 && ops[1].value == 0 })
}

// Silence is the only sign of a loss, so the limits are tested with exact times.
func TestSilence(t *testing.T) {
	t.Parallel()
	engine := announcement(mambanet.Identity{Manufacturer: 1, Product: 13, Unique: 1}, mambanet.ServiceValid|mambanet.ServiceEngine)
	other := announcement(mambanet.Identity{Manufacturer: 1, Product: 7, Unique: 1}, mambanet.ServiceValid)
	for _, tt := range []struct {
		name  string
		heard map[int]mambanet.Message // by second
		alive int                      // last second at which the console counts as there
	}{
		{"nothing at all", nil, 10},
		{"engine stops, others go on", map[int]mambanet.Message{1: engine, 2: engine, 5: other, 12: other}, 12},
		{"no engine, others every 30 seconds", map[int]mambanet.Message{3: other, 33: other}, 98},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := unconnected(t)
			start := time.Now()
			b.connected, b.heard = true, start
			for second := range 200 {
				now := start.Add(time.Duration(second) * time.Second)
				if m, ok := tt.heard[second]; ok {
					b.handle(m, now)
				}
				if err := b.tick(now); err != nil {
					if second != tt.alive+1 {
						t.Errorf("gone after %d seconds, want %d", second, tt.alive+1)
					}
					return
				}
			}
			t.Error("never gone")
		})
	}
}

func TestSensorRefuses(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	for _, tt := range []struct {
		name   string
		panel  int
		object uint16
		value  float64
	}{
		{"unknown panel", 9, 1104, 1},
		{"panel that is not set up", 3, 1104, 1},
		{"unknown object", 1, 1144, 1},
		{"object without a sensor", 1, 1024, 1},
		{"fader above the range", 1, 1104, 1024},
		{"fader below the range", 1, 1104, -1},
		{"button with another value", 1, 1040, 2},
		{"encoder step too large", 1, 1032, 128},
		{"half a step", 1, 1032, 0.5},
		{"no number", 1, 1104, math.NaN()},
		{"infinite", 1, 1104, math.Inf(1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.Sensor(tt.panel, tt.object, tt.value); err == nil {
				t.Error("accepted")
			}
		})
	}
	time.Sleep(2 * tickEvery)
	if ops, _ := c.received(); len(ops) != 0 {
		t.Errorf("sent anyway: %v", ops)
	}
}

func TestSlowSubscriber(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	block := make(chan struct{})
	slow := &viewer{}
	calls := 0
	defer s.Subscribe(func(state State, updates []Update) {
		calls++
		if calls == 2 {
			<-block
		}
		slow.receive(state, updates)
	})()
	eventually(t, "the slow one gets the first values", func() bool { return slow.has(Update{1, 1104, 512.0}) })
	for i := range 200 {
		c.set(1000, 1104, position(uint32(i)))
	}
	eventually(t, "the other one gets everything", func() bool { return s.viewer.has(Update{1, 1104, 199.0}) })
	s.mu.Lock()
	for sub := range s.subscribers {
		if len(sub.queue) > 1 {
			t.Errorf("%d calls are waiting for a slow subscriber, want them merged into 1", len(sub.queue))
		}
	}
	s.mu.Unlock()
	operate(t, s, 1, 1032, 1)
	eventually(t, "operating goes on", func() bool { ops, _ := c.received(); return len(ops) == 1 })
	c.drop()
	eventually(t, "the other one sees the loss", func() bool { return !s.viewer.now().Rack })
	c.comeBack()
	s.ready(t)
	close(block)
	eventually(t, "the slow one catches up", func() bool { return slow.now().Rack && slow.has(Update{1, 1104, 199.0}) })
	slow.mu.Lock()
	defer slow.mu.Unlock()
	if !slices.ContainsFunc(slow.states, func(s State) bool { return !s.Rack }) {
		t.Error("the slow one never heard that the old values were stale")
	}
}

func TestCancelStopsCalls(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, nil)
	s.ready(t)
	v := &viewer{}
	cancel := s.Subscribe(v.receive)
	eventually(t, "the subscriber is working", func() bool { return v.has(Update{1, 1104, 512.0}) })
	cancel()
	c.set(1000, 1104, position(1))
	eventually(t, "others still get changes", func() bool { return s.viewer.has(Update{1, 1104, 1.0}) })
	if v.has(Update{1, 1104, 1.0}) {
		t.Error("called after cancel")
	}
}

func TestNothingSetUpOnTheConsole(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	s := connect(t, c, func(b *Bridge) {
		none, err := New(Config{Address: b.address, Panels: testPanels[2:]}, b.log)
		if err != nil {
			t.Fatal(err)
		}
		b.panels, b.nodes, b.state = none.panels, none.nodes, none.state
	})
	eventually(t, "the problem shows", func() bool { return s.viewer.now() == State{Problem: problemNoPanels} })
	time.Sleep(3 * tickEvery)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.messages != 0 {
		t.Errorf("%d messages, want none", c.messages)
	}
	if p := s.Panels(); len(p) != 1 || p[0].Configured {
		t.Errorf("panels %v, want the one that is not set up", p)
	}
}

func TestNew(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	b, err := New(Config{Address: "console:34848", Panels: append([]PanelConfig{
		{Kind: "meter", Unique: 5, Firmware: 8, Title: "Meters", Configured: true},
		{Kind: "fader", Unique: 6, Firmware: 3, Title: "Newer", Configured: true},
	}, testPanels...)}, logger)
	if err != nil {
		t.Fatal(err)
	}
	want := []Panel{
		{N: 3, Kind: "fader", Title: "Modules 1-4", Configured: true, Top: 10},
		{N: 4, Kind: "monitor", Title: "Monitor", Configured: true},
		{N: 5, Kind: "fader", Title: "Modules 5-8"},
	}
	if got := b.Panels(); !slices.Equal(got, want) {
		t.Errorf("panels %v, want %v", got, want)
	}
	if len(b.nodes) != 2 {
		t.Errorf("%d nodes, want one for each panel that is set up", len(b.nodes))
	}
	if got := []string{b.nodes[0].Name, b.nodes[1].Name}; !slices.Equal(got, []string{"Desk left", "Monitor"}) {
		t.Errorf("node names %q, want the one from the console, or else the title", got)
	}
	for name, c := range map[string]Config{
		"no address":     {Panels: testPanels},
		"no unique id":   {Address: "a:1", Panels: []PanelConfig{{Kind: "fader", Firmware: 2, Configured: true}}},
		"the same twice": {Address: "a:1", Panels: []PanelConfig{testPanels[0], testPanels[0]}},
	} {
		if _, err := New(c, logger); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
