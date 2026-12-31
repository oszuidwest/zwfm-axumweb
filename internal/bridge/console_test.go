// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

const engineAddress = 2

// operation is a sensor message as the console received it.
type operation struct {
	product uint16
	object  uint16
	value   int
	at      time.Time
}

// fakeNode is what the engine and the address server know about one of our nodes.
type fakeNode struct {
	address  uint32
	loaded   bool // the engine has read firmware version and object count
	peer     net.Addr
	lastSeen time.Time
}

// console plays the gateway, address server and engine as far as the bridge notices.
// It follows three rules from the C sources: the engine ignores a panel until it has
// loaded it, the address server ignores requests within strict time, and the gateway
// forgets a UDP client together with its last node.
type console struct {
	t      *testing.T
	udp    *net.UDPConn
	engine time.Duration // time between two announcements of the engine
	strict time.Duration // 0: the address server always answers

	mu         sync.Mutex
	peer       net.Addr        // nil when the gateway has forgotten the client
	down       bool            // hears and says nothing
	noAddress  bool            // the address server is away
	notLoading map[uint16]bool // products the engine does not load yet
	nodes      map[mambanet.Identity]*fakeNode
	values     map[uint16]map[uint16]mambanet.Value // per product
	announced  []mambanet.AddressMessage
	operations []operation
	ignored    []operation // received before the engine had loaded the panel
	messages   int
}

func newConsole(t *testing.T) *console {
	t.Helper()
	c := &console{
		t: t, engine: 50 * time.Millisecond, nodes: map[mambanet.Identity]*fakeNode{}, notLoading: map[uint16]bool{},
		values: map[uint16]map[uint16]mambanet.Value{
			1000: {
				1024: {Type: mambanet.Octets, Data: []byte(" Mod 1  ")},
				1104: mambanet.UintValue(512, 2),
			},
			1002: {
				1080: {Type: mambanet.Bits, Data: []byte{0x41}},
				1087: {Type: mambanet.Octets, Data: []byte("secret-user")},
			},
		},
	}
	var running sync.WaitGroup
	stop := make(chan struct{})
	var err error
	if c.udp, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}); err != nil {
		t.Fatal(err)
	}
	running.Go(c.read)
	running.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(c.engine):
				c.mu.Lock()
				c.send(announcement(mambanet.Identity{Manufacturer: 1, Product: 13, Unique: 1}, mambanet.ServiceValid|mambanet.ServiceEngine))
				c.mu.Unlock()
			}
		}
	})
	t.Cleanup(func() {
		close(stop)
		c.udp.Close()
		running.Wait()
	})
	return c
}

func announcement(id mambanet.Identity, services byte) mambanet.Message {
	return broadcast(engineAddress, mambanet.AddressMessage{Identity: id, Address: engineAddress, Services: services})
}

func assignment(id mambanet.Identity, address uint32) mambanet.Message {
	return broadcast(1, mambanet.AddressMessage{
		Identity: id, Action: mambanet.AddressAssign,
		Address: address, Engine: engineAddress, Services: mambanet.ServiceValid,
	})
}

func broadcast(from uint32, a mambanet.AddressMessage) mambanet.Message {
	data, _ := a.MarshalBinary() // never fails
	return mambanet.Message{To: mambanet.Broadcast, From: from, Data: data}
}

func (c *console) address() string {
	return c.udp.LocalAddr().String()
}

func (c *console) read() {
	buf := make([]byte, 4096)
	for {
		n, peer, err := c.udp.ReadFrom(buf)
		if err != nil {
			return
		}
		var d mambanet.Decoder
		messages := d.Feed(buf[:n])
		if len(messages) != 1 {
			c.t.Errorf("datagram with %d messages, want 1", len(messages))
		}
		c.mu.Lock()
		if !c.down {
			c.peer = peer
			for _, m := range messages {
				c.handle(m)
			}
		}
		c.mu.Unlock()
	}
}

// send puts all messages in one datagram.
func (c *console) send(messages ...mambanet.Message) {
	var block []byte
	for _, m := range messages {
		raw, err := m.MarshalBinary()
		if err != nil {
			c.t.Error(err)
		}
		block = append(block, raw...)
	}
	if !c.down && c.peer != nil {
		_, _ = c.udp.WriteTo(block, c.peer)
	}
}

func (c *console) object(n *fakeNode, number uint16, action mambanet.ObjectAction, v mambanet.Value) mambanet.Message {
	data, err := mambanet.ObjectMessage{Number: number, Action: action, Value: v}.MarshalBinary()
	if err != nil {
		c.t.Error(err)
	}
	return mambanet.Message{To: n.address, From: engineAddress, ID: 7, Type: mambanet.TypeObject, Data: data}
}

func (c *console) handle(m mambanet.Message) {
	c.messages++
	if m.Type == mambanet.TypeAddress {
		a, err := mambanet.ParseAddress(m.Data)
		if err != nil {
			c.t.Error(err)
		}
		c.address0(a)
		return
	}
	for id, n := range c.nodes {
		if n.address != m.From {
			continue
		}
		o, err := mambanet.ParseObject(m.Data)
		if err != nil {
			c.t.Error(err)
			return
		}
		value, _ := o.Value.Number()
		switch {
		case o.Action == mambanet.SensorResponse && o.Number == 7 && value == 2 && !c.notLoading[id.Product]:
			c.send(c.object(n, 13, mambanet.GetSensor, mambanet.Value{}))
		case o.Action == mambanet.SensorResponse && o.Number == 13 && (value == 120 || value == 65):
			n.loaded = true
			var all []mambanet.Message
			for _, number := range slices.Sorted(maps.Keys(c.values[id.Product])) {
				all = append(all, c.object(n, number, mambanet.SetActuator, c.values[id.Product][number]))
			}
			c.send(all...)
		case o.Action == mambanet.SensorChanged:
			op := operation{id.Product, o.Number, int(value), time.Now()}
			if m.ID != 0 {
				answer := c.object(n, o.Number, mambanet.SensorResponse, o.Value)
				answer.ID, answer.Ack = m.ID, true
				c.send(answer)
			}
			if n.loaded {
				c.operations = append(c.operations, op)
			} else {
				c.ignored = append(c.ignored, op)
			}
		}
	}
}

// address0 handles an announcement of one of our nodes.
func (c *console) address0(a mambanet.AddressMessage) {
	c.announced = append(c.announced, a)
	n := c.nodes[a.Identity]
	if n == nil {
		n = &fakeNode{address: uint32(10 + len(c.nodes))}
		c.nodes[a.Identity] = n
	}
	recent := time.Since(n.lastSeen) < c.strict
	if a.Services&mambanet.ServiceValid != 0 {
		n.lastSeen, n.peer = time.Now(), c.peer
		c.send(c.object(n, 7, mambanet.GetSensor, mambanet.Value{}))
		return
	}
	old := n.peer
	n.loaded, n.peer = false, nil
	if c.peer != nil && old != nil && old.String() == c.peer.String() {
		left := func(n *fakeNode) bool { return n.peer != nil }
		if !slices.ContainsFunc(slices.Collect(maps.Values(c.nodes)), left) {
			c.peer = nil // the gateway forgets the client; the answer below gets lost
		}
	}
	if recent || c.noAddress {
		return
	}
	n.lastSeen = time.Now()
	c.send(assignment(a.Identity, n.address))
}

// set changes a value on the console and tells the panel.
func (c *console) set(product, object uint16, v mambanet.Value) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.values[product][object] = v
	for id, n := range c.nodes {
		if id.Product == product && n.loaded {
			c.send(c.object(n, object, mambanet.SetActuator, v))
		}
	}
}

// load lets the engine load a panel it was not loading.
func (c *console) load(product uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.notLoading, product)
	for id, n := range c.nodes {
		if id.Product == product {
			c.send(c.object(n, 7, mambanet.GetSensor, mambanet.Value{}))
		}
	}
}

// drop makes the console silent and lets the gateway forget its client and nodes.
func (c *console) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down, c.peer = true, nil
	for _, n := range c.nodes {
		n.peer = nil
	}
}

func (c *console) comeBack() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = false
	c.announced = nil
}

func (c *console) received() (operations, ignored []operation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.operations), slices.Clone(c.ignored)
}

// viewer is a subscriber that keeps what a browser would show.
type viewer struct {
	mu     sync.Mutex
	state  State
	states []State
	values map[Update]bool
}

func (v *viewer) receive(s State, updates []Update) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !s.Rack || v.values == nil {
		v.values = map[Update]bool{}
	}
	v.state = s
	v.states = append(v.states, s)
	for _, u := range updates {
		maps.DeleteFunc(v.values, func(old Update, _ bool) bool { return old.Panel == u.Panel && old.Object == u.Object })
		v.values[u] = true
	}
}

func (v *viewer) has(want ...Update) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, u := range want {
		if !v.values[u] {
			return false
		}
	}
	return true
}

func (v *viewer) now() State {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

var testPanels = []PanelConfig{
	{Kind: "fader", Unique: 31, Firmware: 2, Title: "Modules 1-4", Name: "Desk left", Configured: true, Top: 10},
	{Kind: "monitor", Unique: 32, Firmware: 2, Title: "Monitor", Configured: true},
	{Kind: "fader", Unique: 33, Firmware: 2, Title: "Modules 5-8"},
}

// session is a running bridge with short times.
type session struct {
	*Bridge
	viewer *viewer
	log    *logBuffer
	stop   func() // ends Run and waits for it
}

// unconnected returns a bridge without a connection: the test gives it the messages and the time.
func unconnected(t *testing.T) *Bridge {
	t.Helper()
	b, err := New(Config{Address: "unused", Panels: testPanels}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func connect(t *testing.T, c *console, change func(*Bridge)) *session {
	t.Helper()
	log := &logBuffer{}
	logger := slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b, err := New(Config{Address: c.address(), Panels: testPanels}, logger)
	if err != nil {
		t.Fatal(err)
	}
	b.retryFirst = 20 * time.Millisecond
	b.limits = limits{quiet: time.Hour, engine: 500 * time.Millisecond, others: 5 * time.Second, repeat: 250 * time.Millisecond, program: 300 * time.Millisecond}
	if change != nil {
		change(b)
	}
	return start(t, b, log)
}

// start runs b until the end of the test, and shows its log if the test fails.
func start(t *testing.T, b *Bridge, log *logBuffer) *session {
	t.Helper()
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(log)
		}
	})
	s := &session{Bridge: b, viewer: &viewer{}, log: log}
	cancelView := b.Subscribe(s.viewer.receive)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.Run(ctx)
	}()
	s.stop = func() {
		cancel()
		<-done
		cancelView()
	}
	t.Cleanup(s.stop)
	return s
}

// logBuffer is a log that can be read while the bridge runs.
type logBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// ready waits until the console has loaded both panels and the viewer shows them.
func (s *session) ready(t *testing.T) {
	t.Helper()
	eventually(t, "both panels show their values", func() bool {
		return s.viewer.now().Rack && s.viewer.has(Update{1, 1024, "Mod 1"}, Update{2, 1080, 65.0})
	})
	s.engineHeard(t)
}

// engineHeard waits for the first announcement of the engine. Before that a loss is
// noticed only after limits.others.
func (s *session) engineHeard(t *testing.T) {
	t.Helper()
	eventually(t, "the engine announces itself", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.engine.IsZero()
	})
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("did not happen: %s", what)
}

func operate(t *testing.T, s *session, panel int, object uint16, value float64) {
	t.Helper()
	if err := s.Sensor(panel, object, value); err != nil {
		t.Fatalf("panel %d object %d value %v: %v", panel, object, value, err)
	}
}
