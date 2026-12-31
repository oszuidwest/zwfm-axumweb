// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/lab/rack"
)

// events keeps what the simulated console reports.
type events struct {
	mu   sync.Mutex
	list []string
}

func (e *events) add(event rack.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, event.Text)
}

// with returns the events that contain a text.
func (e *events) with(text string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(e.list), func(s string) bool { return !strings.Contains(s, text) })
}

func startRack(t *testing.T, options rack.Options) (*rack.Rack, *events) {
	t.Helper()
	seen := &events{}
	options.Log = seen.add
	options.Panels = rack.Panels(2, true, false)
	r, err := rack.Start(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r, seen
}

// runOn runs a bridge for all panels of r.
func runOn(t *testing.T, r *rack.Rack, config Config, engine time.Duration) *session {
	t.Helper()
	config.Address = r.Addr()
	for _, p := range r.Panels() {
		config.Panels = append(config.Panels, PanelConfig{
			Kind: p.Kind, Unique: p.Unique, Firmware: p.Firmware, Title: p.Title, Name: p.Name, Configured: p.Configured,
		})
	}
	log := &logBuffer{}
	b, err := New(config, slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	b.retryFirst = 20 * time.Millisecond
	b.limits.engine = engine
	b.limits.quiet = min(b.limits.quiet, engine/2)
	return start(t, b, log)
}

// loaded waits until the console has sent the state of all three panels, and the
// engine has announced itself.
func loaded(t *testing.T, s *session) {
	t.Helper()
	eventually(t, "all panels show their values", func() bool {
		s.viewer.mu.Lock()
		defer s.viewer.mu.Unlock()
		panels := map[int]bool{}
		for u := range s.viewer.values {
			panels[u.Panel] = true
		}
		return s.viewer.state == State{Rack: true} && len(panels) == 3
	})
	s.engineHeard(t)
}

// freePort returns a port below the ones the system gives to other tests by itself.
func freePort(t *testing.T) int {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(10000)
		if conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: port}); err == nil {
			conn.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

// The whole way against the simulated console, which follows the C sources of all
// programs on the console.
func TestAgainstSimulatedConsole(t *testing.T) {
	t.Parallel()
	r, seen := startRack(t, rack.Options{RequestHold: time.Millisecond})
	s := runOn(t, r, Config{}, 5*time.Second)
	loaded(t, s)

	const fader, onButton = 1104, 1060
	operate(t, s, 1, fader, 800)
	eventually(t, "the fader moves", func() bool { return r.Module(1).Fader() > 700 })
	on := r.Module(5).On // the first module of the second panel
	operate(t, s, 2, onButton, 1)
	operate(t, s, 2, onButton, 0)
	eventually(t, "the module switches", func() bool { return r.Module(5).On != on })

	// Module 1 is off. It goes on, and the console restarts while the button is
	// held, which switches all modules off. The release must not put it on air.
	operate(t, s, 1, onButton, 1)
	eventually(t, "module 1 goes on", func() bool { return r.Module(1).On })
	s.viewer.mu.Lock()
	before := len(s.viewer.states)
	s.viewer.mu.Unlock()
	if err := r.Restart(6 * time.Second); err != nil {
		t.Fatal(err)
	}
	loaded(t, s)
	s.viewer.mu.Lock()
	if !slices.Contains(s.viewer.states[before:], State{Problem: problemNoConnection}) {
		t.Error("the loss of the console did not show")
	}
	s.viewer.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	if r.Module(1).On {
		t.Error("module 1 went on by itself after the restart")
	}
	s.stop()

	if got := len(seen.with(fmt.Sprintf("object %d = ", fader))); got != 1 {
		t.Errorf("the fader was sent %d times, want once", got)
	}
	if errs := r.Errors(); len(errs) > 0 {
		t.Errorf("the console rejected:\n%s", strings.Join(errs, "\n"))
	}
}

// The connection breaks while two buttons are held, and the engine goes on. Both are
// still on, so both are released.
func TestNetworkBreakWithHeldButtons(t *testing.T) {
	t.Parallel()
	r, _ := startRack(t, rack.Options{RequestHold: time.Millisecond})
	s := runOn(t, r, Config{}, 5*time.Second)
	loaded(t, s)
	const talkback, onButton = 1044, 1061
	operate(t, s, 1, talkback, 1)
	operate(t, s, 1, onButton, 1)
	eventually(t, "both are on", func() bool { return r.Module(1).Talkback && r.Module(2).On })
	r.CutNetwork(true)
	eventually(t, "the bridge gives up the connection", func() bool {
		return strings.Contains(s.log.String(), "no connection with the console")
	})
	r.CutNetwork(false)
	loaded(t, s)
	eventually(t, "both are off", func() bool { return !r.Module(1).Talkback && !r.Module(2).On })
}

// The buttons are let go while the network is away for a second, too short to notice.
func TestReleaseDuringShortSilence(t *testing.T) {
	t.Parallel()
	r, _ := startRack(t, rack.Options{RequestHold: time.Millisecond})
	s := runOn(t, r, Config{}, 10*time.Second)
	loaded(t, s)
	const talkback, onButton = 1044, 1061
	operate(t, s, 1, talkback, 1)
	operate(t, s, 1, onButton, 1)
	eventually(t, "both are on", func() bool { return r.Module(1).Talkback && r.Module(2).On })
	time.Sleep(longPress)
	r.CutNetwork(true)
	operate(t, s, 1, talkback, 0)
	operate(t, s, 1, onButton, 0)
	time.Sleep(time.Second)
	r.CutNetwork(false)
	eventually(t, "both are off", func() bool { return !r.Module(1).Talkback && !r.Module(2).On })
	eventually(t, "nothing is pending", func() bool { return !s.Pending() })
	if s.viewer.now() != (State{Rack: true}) {
		t.Errorf("state is %+v", s.viewer.now())
	}
}

// The network is away for 5 seconds, too short to connect again.
func TestShortSilence(t *testing.T) {
	t.Parallel()
	const talkback, on1, on2 = 1044, 1060, 1061
	for _, tt := range []struct {
		name string
		held []uint16
	}{
		{"nothing held", nil},
		{"buttons held", []uint16{talkback, on1, on2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, seen := startRack(t, rack.Options{RequestHold: time.Millisecond})
			s := runOn(t, r, Config{}, 10*time.Second)
			loaded(t, s)
			for _, object := range tt.held {
				operate(t, s, 1, object, 1)
			}
			eventually(t, "the buttons are on", func() bool {
				return tt.held == nil || r.Module(1).Talkback && r.Module(1).On && r.Module(2).On
			})
			requests := func() int { return len(seen.with("gets its address")) + len(seen.with("address request")) }
			before := requests()

			r.CutNetwork(true)
			began := time.Now()
			r.Change(1, func(m *rack.Module) { // on the console itself
				m.On = false
				m.SetFader(600)
			})
			eventually(t, "the silence shows", func() bool { return s.viewer.now() == State{Problem: problemNoConnection} })
			if took := time.Since(began); took < 2500*time.Millisecond || took > 5*time.Second {
				t.Errorf("silence shows after %v, want about 4 seconds", took)
			}
			if err := s.Sensor(1, 1104, 5); err == nil {
				t.Error("operating works during the silence")
			}
			if s.Pending() != (tt.held != nil) {
				t.Errorf("pending is %v", s.Pending())
			}
			time.Sleep(time.Until(began.Add(5 * time.Second)))
			if n := requests() - before; n != 0 {
				t.Errorf("%d address requests during the silence", n)
			}
			r.CutNetwork(false)

			back := time.Now()
			loaded(t, s)
			if took := time.Since(back); took > 4*time.Second {
				t.Errorf("back after %v: the first request went out during the silence", took)
			}
			eventually(t, "the fader shows its new position", func() bool {
				return s.viewer.has(Update{1, 1104, float64(r.Module(1).Fader())})
			})
			eventually(t, "nothing is pending", func() bool { return !s.Pending() })
			time.Sleep(200 * time.Millisecond)
			if tt.held != nil && (r.Module(1).Talkback || r.Module(2).On) {
				t.Error("a held button is still on")
			}
			if r.Module(1).On {
				t.Error("the release switched module 1 on, which went off during the silence")
			}
			for _, object := range tt.held {
				want := 2 // the press and one release
				if object == on1 {
					want = 1
				}
				if got := seen.with(fmt.Sprintf("object %d = ", object)); len(got) != want {
					t.Errorf("console got %q, want %d operations", got, want)
				}
			}
			if n := requests() - before; n != 3 {
				t.Errorf("%d address requests, want one for each panel", n)
			}
			if strings.Contains(s.log.String(), "no connection with the console") {
				t.Error("the bridge connected again")
			}
			operate(t, s, 1, on2, 1)
			operate(t, s, 1, on2, 0)
			eventually(t, "operating works again", func() bool { return r.Module(2).On })
		})
	}
}

// The gateway of a real console must see one client, see Config.LocalPort. When it
// still knows the nodes at a reconnect, it forgets the client before the address
// server can answer; only the next request, 6 seconds later, gets an address.
func TestOneClientForTheGateway(t *testing.T) {
	t.Parallel()
	r, seen := startRack(t, rack.Options{RequestHold: time.Millisecond})
	port := freePort(t)
	first := runOn(t, r, Config{LocalPort: port}, 10*time.Second)
	loaded(t, first)
	first.mu.Lock()
	first.limits.engine = 120 * time.Millisecond // as if the console does not answer
	first.mu.Unlock()
	eventually(t, "the bridge connects several times", func() bool {
		return strings.Count(first.log.String(), "no connection with the console") >= 3
	})
	if len(seen.with("new UDP client")) < 2 {
		t.Error("the gateway got nothing from the new connections")
	}
	first.mu.Lock()
	first.limits.engine = 10 * time.Second
	first.mu.Unlock()
	eventually(t, "the loss shows", func() bool { return !first.viewer.now().Rack })
	loaded(t, first)
	if len(seen.with("forgotten")) == 0 {
		t.Error("the gateway never forgot the client, so this did not test the second request")
	}
	first.stop()
	first.viewer.mu.Lock()
	if slices.Contains(first.viewer.states, State{Problem: problemNoAddress}) {
		t.Error("waiting for the second request already counted as no address")
	}
	first.viewer.mu.Unlock()

	second := runOn(t, r, Config{LocalPort: port}, 10*time.Second)
	loaded(t, second)
	if n := r.Clients(); n != 1 {
		t.Errorf("the gateway keeps %d clients, want 1", n)
	}
	for _, event := range seen.with("new UDP client") {
		if !strings.HasSuffix(event, fmt.Sprintf(":%d", port)) {
			t.Errorf("%s, want only port %d", event, port)
		}
	}
}

func TestLocalPortTaken(t *testing.T) {
	t.Parallel()
	c := newConsole(t)
	port := freePort(t)
	taken, err := net.ListenUDP("udp", &net.UDPAddr{Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	s := connect(t, c, func(b *Bridge) { b.localPort = port })
	eventually(t, "the problem shows", func() bool { return s.viewer.now() == State{Problem: problemNoConnection} })
	time.Sleep(200 * time.Millisecond) // several more attempts
	c.mu.Lock()
	if c.messages != 0 {
		t.Errorf("%d messages from another port", c.messages)
	}
	c.mu.Unlock()
	taken.Close()
	s.ready(t)
	c.mu.Lock()
	if got := c.peer.(*net.UDPAddr).Port; got != port {
		t.Errorf("sends from port %d, want %d", got, port)
	}
	c.mu.Unlock()
	s.stop()
	if want := fmt.Sprintf("local UDP port %d is not free", port); !strings.Contains(s.log.String(), want) {
		t.Errorf("log does not say %q:\n%s", want, s.log)
	}
}
