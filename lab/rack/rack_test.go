// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

// panelClient is a minimal software panel, written with the codec only.
type panelClient struct {
	t        *testing.T
	conn     net.Conn
	id       mambanet.Identity
	firmware byte
	name     string
	objects  []object

	mu       sync.Mutex
	address  uint32
	silent   uint16 // does not confirm values for this object
	received []mambanet.Message
}

func (c *panelClient) connect(addr string) {
	c.t.Helper()
	conn, err := net.Dial("udp", addr)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { conn.Close() })
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	go func() {
		var decoder mambanet.Decoder
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			for _, m := range decoder.Feed(buf[:n]) {
				c.handle(m)
			}
		}
	}()
}

func (c *panelClient) handle(m mambanet.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.received = append(c.received, m)
	if m.Type == mambanet.TypeAddress {
		a, err := mambanet.ParseAddress(m.Data)
		if err == nil && a.Action == addressResponse && a.Identity == c.id {
			c.address = a.Address
			c.announceLocked()
		}
		return
	}
	o, err := mambanet.ParseObject(m.Data)
	if err != nil || m.To != c.address || m.Ack || (o.Action == setActuator && o.Number == c.silent) {
		return
	}
	answer := mambanet.ObjectMessage{Number: o.Number, Action: o.Action + 1}
	i := int(o.Number) - 1024
	switch {
	case o.Action == setActuator:
		answer.Action, answer.Value = actuatorAnswer, o.Value
	case o.Action == getActuator && o.Number == 1:
		answer.Value = mambanet.Value{Type: mambanet.Octets, Data: append([]byte(c.name), make([]byte, 32-len(c.name))...)}
	case o.Action == getSensor && o.Number == 7:
		answer.Value = mambanet.UintValue(uint32(c.firmware), 1)
	case o.Action == getSensor && o.Number == 13:
		answer.Value = mambanet.UintValue(uint32(len(c.objects)), 2)
	case o.Action == getSensor && o.Number == 15:
		answer.Value = mambanet.Value{Type: mambanet.Octets, Data: make([]byte, 6)}
	case o.Action == getSensor:
		answer.Value = mambanet.StateValue(0, 1)
		if c.objects[i].sensor == mambanet.Uint {
			answer.Value = mambanet.UintValue(900, 2)
		}
	case o.Action == getInfo:
		answer.Value = mambanet.Value{Type: mambanet.Info, Data: infoBytes(c.objects[i])}
	}
	if o.Action != setActuator || m.ID != 0 {
		c.sendLocked(m.From, m.ID, m.ID != 0, answer)
	}
}

func infoBytes(o object) []byte {
	b := append(make([]byte, 0, 64), o.name...)
	b = append(b, make([]byte, 32-len(o.name))...)
	put := func(kind mambanet.DataType, size byte, limits ...float64) {
		b = append(b, byte(kind), size)
		for _, v := range limits {
			switch kind {
			case mambanet.NoData:
			case mambanet.Float:
				b = append(b, mambanet.FloatValue(float32(v), int(size)).Data...)
			case mambanet.Sint:
				b = append(b, mambanet.SintValue(int32(v), int(size)).Data...)
			default:
				b = append(b, mambanet.UintValue(uint32(v), limitSize(kind, size)).Data...)
			}
		}
	}
	b = append(b, o.services())
	put(o.sensor, o.sensorSize, o.sensorMin, o.sensorMax)
	put(o.actuator, o.actuatorSize, o.actMin, o.actMax, o.actDef)
	return b
}

func (c *panelClient) write(m mambanet.Message) {
	b, err := m.MarshalBinary()
	if err != nil {
		c.t.Error(err)
		return
	}
	_, _ = c.conn.Write(b)
}

func (c *panelClient) sendLocked(to, id uint32, ack bool, o mambanet.ObjectMessage) {
	b, err := o.MarshalBinary()
	if err != nil {
		c.t.Error(err)
		return
	}
	c.write(mambanet.Message{To: to, From: c.address, ID: id, Type: mambanet.TypeObject, Ack: ack, Data: b})
}

func (c *panelClient) announceLocked() {
	a := mambanet.AddressMessage{Identity: c.id, Address: c.address, Services: valid}
	if c.address == 0 {
		a.Services = 0
	}
	c.write(broadcast(c.address, a))
}

// request asks for an address, as a node does that has none.
func (c *panelClient) request() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.address = 0
	c.announceLocked()
}

func (c *panelClient) sensor(number uint16, v mambanet.Value) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sendLocked(mambanet.Broadcast, 0, false, mambanet.ObjectMessage{Number: number, Action: sensorChanged, Value: v})
}

func (c *panelClient) button(number uint16, on uint32) {
	c.sensor(number, mambanet.StateValue(on, 1))
}

func (c *panelClient) currentAddress() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.address
}

// objectMessages returns what came in from the engine with this action, in order.
func (c *panelClient) objectMessages(from uint32, action mambanet.ObjectAction) (list []mambanet.ObjectMessage, ids []uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.received {
		if m.Type != mambanet.TypeObject || m.From != from {
			continue
		}
		if o, err := mambanet.ParseObject(m.Data); err == nil && o.Action == action {
			list, ids = append(list, o), append(ids, m.ID)
		}
	}
	return list, ids
}

// last returns the last value of an object.
func (c *panelClient) last(number uint16) []byte {
	list, _ := c.objectMessages(engine, setActuator)
	for _, o := range slices.Backward(list) {
		if o.Number == number {
			return o.Data
		}
	}
	return nil
}

func startRack(t *testing.T, o Options) *Rack {
	t.Helper()
	r, err := Start(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func newPanel(t *testing.T, product, unique uint16) *panelClient {
	c := &panelClient{t: t, id: mambanet.Identity{Manufacturer: 1, Product: product, Unique: unique}, firmware: 2}
	if product == 1003 {
		c.firmware = 8
	}
	for kind, number := range products {
		if number == product {
			c.name = fmt.Sprintf("Studio %s %d", kind, unique)
		}
	}
	c.objects = objectsOf(product, c.firmware)
	return c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("no %s within 5 seconds", what)
}

func ready(r *Rack, address uint32) bool {
	return slices.ContainsFunc(r.Nodes(), func(n Node) bool { return n.Address == address && n.Ready })
}

// online connects a panel and waits until the console has loaded it.
func online(t *testing.T, r *Rack, c *panelClient) {
	t.Helper()
	c.connect(r.Addr())
	c.request()
	eventually(t, "loaded panel", func() bool { return c.currentAddress() != 0 && ready(r, c.currentAddress()) })
}

func noErrors(t *testing.T, r *Rack) {
	t.Helper()
	if e := r.Errors(); len(e) != 0 {
		t.Errorf("%d errors, the first: %s", len(e), strings.Join(e[:min(len(e), 5)], "; "))
	}
}

func TestAddresses(t *testing.T) {
	t.Parallel()
	r := startRack(t, Options{RequestHold: 400 * time.Millisecond})
	known, unknown := newPanel(t, 1000, 102), newPanel(t, 1000, 999)
	online(t, r, known)
	online(t, r, unknown)
	if a := known.currentAddress(); a != 0x21 {
		t.Errorf("known panel has address %08X, want 00000021", a)
	}
	if a := unknown.currentAddress(); a != 5 { // 1 to 4 are the console itself
		t.Errorf("new panel has address %08X, want 00000005", a)
	}
	noErrors(t, r)
}

func TestRequestHold(t *testing.T) {
	r := startRack(t, Options{RequestHold: 400 * time.Millisecond})
	c := newPanel(t, 1000, 101)
	online(t, r, c)
	began := time.Now()
	c.request() // makes the gateway forget the client, so the answer to this one would get lost
	time.Sleep(100 * time.Millisecond)
	c.request()
	time.Sleep(100 * time.Millisecond)
	if c.currentAddress() != 0 {
		t.Fatal("the request within the hold time was answered")
	}
	time.Sleep(time.Until(began.Add(450 * time.Millisecond)))
	c.request()
	eventually(t, "answer after the hold time", func() bool { return c.currentAddress() == 0x20 })
}

// The gateway forgets the client while it handles the invalid announcement of a node it
// knows, so the reply of the address server does not arrive.
func TestReplyLostAfterInvalid(t *testing.T) {
	r := startRack(t, Options{RequestHold: 100 * time.Millisecond})
	c := newPanel(t, 1000, 101)
	online(t, r, c)
	time.Sleep(150 * time.Millisecond)
	c.request()
	time.Sleep(150 * time.Millisecond)
	if c.currentAddress() != 0 || r.Clients() != 0 {
		t.Fatalf("address %d with %d clients, want no answer and a forgotten client", c.currentAddress(), r.Clients())
	}
	c.request()
	eventually(t, "answer to the second request", func() bool { return c.currentAddress() == 0x20 })
}

func TestStartOrder(t *testing.T) {
	t.Parallel()
	r := startRack(t, Options{})
	c := newPanel(t, 1000, 103)
	online(t, r, c)
	eventually(t, "object information", func() bool {
		list, _ := c.objectMessages(learner, getInfo)
		return len(list) >= 120
	})
	eventually(t, "last state", func() bool { return c.last(1107) != nil })

	asked, ids := c.objectMessages(engine, getSensor)
	if len(asked) < 2 || asked[0].Number != 7 || asked[len(asked)-1].Number != 13 || slices.Max(ids) != 0 {
		t.Errorf("engine asked %v with ids %v, want 7 and then 13 without id", asked, ids)
	}
	sent, ids := c.objectMessages(engine, setActuator)
	var numbers []uint16
	for i, o := range sent {
		numbers = append(numbers, o.Number)
		if isFader := o.Number >= 1104 && o.Number < 1108; isFader != (ids[i] == 0) {
			t.Errorf("object %d has message id %d", o.Number, ids[i])
		}
	}
	// Colors first, then the state in the order of the objects.
	if len(numbers) < 9 || !slices.Equal(numbers[:9], []uint16{1112, 1113, 1114, 1115, 1120, 1121, 1122, 1123, 1024}) || !slices.IsSorted(numbers[8:]) {
		t.Errorf("order of values: %v", numbers)
	}
	for _, unassigned := range []uint16{1052, 1108, 1116} {
		if slices.Contains(numbers, unassigned) {
			t.Errorf("object %d has no function but got a value", unassigned)
		}
	}
	// The third panel starts at module 9.
	if got := c.last(1024); string(got) != " Mod 9  " {
		t.Errorf("label %q", got)
	}
	if got := c.last(1025); string(got) != " Mod 10 " {
		t.Errorf("label %q", got)
	}
	if got := c.last(1028); string(got) != "Player 1" {
		t.Errorf("name %q", got)
	}
	noErrors(t, r)
}

func TestRepeatUntilConfirmed(t *testing.T) {
	r := startRack(t, Options{RepeatEvery: 20 * time.Millisecond})
	c := newPanel(t, 1000, 101)
	c.silent = 1028
	online(t, r, c)
	eventually(t, "end of the repeats", func() bool { return len(r.Errors()) > 0 })
	list, ids := c.objectMessages(engine, setActuator)
	times := map[uint16]int{}
	var same []uint32
	for i, o := range list {
		times[o.Number]++
		if o.Number == 1028 {
			same = append(same, ids[i])
		}
	}
	if times[1028] != 15 || len(slices.Compact(same)) != 1 {
		t.Errorf("unconfirmed text sent %d times with ids %v, want 15 times the same id", times[1028], same)
	}
	if times[1029] != 1 {
		t.Errorf("confirmed text sent %d times", times[1029])
	}
	if e := r.Errors(); len(e) != 1 || !strings.Contains(e[0], "did not confirm object 1028") {
		t.Errorf("errors %q", e)
	}
}

func TestFaderEcho(t *testing.T) {
	t.Parallel()
	r := startRack(t, Options{})
	c := newPanel(t, 1000, 102)
	online(t, r, c)
	echoes := func() (list [][]byte) {
		all, _ := c.objectMessages(engine, setActuator)
		for _, o := range all {
			if o.Number == 1105 {
				list = append(list, o.Data)
			}
		}
		return list
	}
	eventually(t, "first position", func() bool { return len(echoes()) == 1 })
	// 815 is in the console's table. 1023 is not: it comes back lower.
	for i, step := range []struct{ sent, want uint32 }{{815, 815}, {815, 815}, {1023, 1019}, {0, 0}} {
		c.sensor(1105, mambanet.UintValue(step.sent, 2))
		eventually(t, "echo", func() bool { return len(echoes()) == i+2 })
		if got := echoes()[i+1]; !bytes.Equal(got, mambanet.UintValue(step.want, 2).Data) {
			t.Errorf("sent %d, echo %v, want %d", step.sent, got, step.want)
		}
	}
	c.sensor(1105, mambanet.UintValue(815, 2))
	eventually(t, "level of module 6", func() bool { return r.Module(6).Fader() == 815 })
	noErrors(t, r)
}

func TestMomentary(t *testing.T) {
	r := startRack(t, Options{})
	c := newPanel(t, 1000, 101)
	online(t, r, c)
	on := func(want byte) func() bool {
		return func() bool { v := c.last(1060); return len(v) == 1 && v[0] == want && r.Module(1).On == (want == 1) }
	}
	eventually(t, "module off", on(0))
	c.button(1060, 1)
	eventually(t, "module on", on(1))
	c.button(1060, 0)
	time.Sleep(100 * time.Millisecond)
	if !on(1)() {
		t.Fatal("a short press did not keep the module on")
	}
	c.button(1060, 1)
	eventually(t, "module off", on(0))
	time.Sleep(momentary + 20*time.Millisecond)
	c.button(1060, 0)
	eventually(t, "module back on after a long press", on(1))
	noErrors(t, r)
}

func TestMonitorPanel(t *testing.T) {
	r := startRack(t, Options{})
	c := newPanel(t, 1002, 201)
	online(t, r, c)
	press := func(number uint16) { c.button(number, 1); c.button(number, 0) }

	press(1049) // Aux 2 of the first monitor bus
	eventually(t, "other source", func() bool { s := r.Monitor().Source[0]; return s[3] && !s[0] })
	press(1049)
	eventually(t, "default source", func() bool { s := r.Monitor().Source[0]; return s[0] && !s[3] })
	press(1059)
	eventually(t, "mute", func() bool { return bytes.Equal(c.last(1059), []byte{1}) })

	r.Change(3, func(m *Module) { m.Bus[BusPFL] = true })
	eventually(t, "PFL light", func() bool { return bytes.Equal(c.last(1074), []byte{1}) })
	press(1074)
	eventually(t, "PFL reset", func() bool { return bytes.Equal(c.last(1074), []byte{0}) && !r.Module(3).Bus[BusPFL] })

	c.sensor(1082, mambanet.UintValue(0, 2))
	eventually(t, "volume", func() bool { return bytes.Equal(c.last(1082), []byte{0, 0}) })
	press(1032)
	eventually(t, "control mode", func() bool { return r.Monitor().Mode == 8 })
	noErrors(t, r)
}

func TestKnobsTakenOverWithoutHardware(t *testing.T) {
	r := startRack(t, Options{NoHardware: true})
	c := newPanel(t, 1002, 201)
	online(t, r, c)
	eventually(t, "position 900 from the panel", func() bool { m := r.Monitor(); return m.Knob(1) > 880 && m.Knob(4) > 880 })
}

func TestRejected(t *testing.T) {
	fader := func(v uint32) mambanet.Value { return mambanet.UintValue(v, 2) }
	tests := []struct {
		name   string
		number uint16
		value  mambanet.Value
		want   string
	}{
		{"out of range", 1104, fader(1024), "1024 is outside 0 to 1023"},
		{"wrong type", 1060, fader(1), "type 1 with 2 bytes"},
		{"light", 1072, mambanet.StateValue(1, 1), "cannot be operated"},
		{"unknown object", 1144, fader(1), "cannot be operated"},
	}
	r := startRack(t, Options{})
	c := newPanel(t, 1000, 101)
	online(t, r, c)
	for i, tt := range tests {
		c.sensor(tt.number, tt.value)
		eventually(t, "error for "+tt.name, func() bool { return len(r.Errors()) == i+1 })
		if got := r.Errors()[i]; !strings.Contains(got, tt.want) {
			t.Errorf("%s: error %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestDatagrams(t *testing.T) {
	r := startRack(t, Options{})
	conn, err := net.Dial("udp", r.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ping, err := broadcast(0, mambanet.AddressMessage{Action: addressPing}).MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write(ping[:len(ping)-3])
	_, _ = conn.Write(ping[len(ping)-3:]) // the gateway joins them, but this is not safe
	_, _ = conn.Write(bytes.Repeat(ping, 512/len(ping)+1))
	eventually(t, "errors", func() bool { return len(r.Errors()) >= 3 })
	got := strings.Join(r.Errors(), "\n")
	for _, want := range []string{"ends in the middle of a message", "reads only 512"} {
		if !strings.Contains(got, want) {
			t.Errorf("no error %q in:\n%s", want, got)
		}
	}
}

func TestPanelChoices(t *testing.T) {
	panels := Panels(1, true, true)
	panels[0].Firmware = 1
	panels = append(panels, Panel{Kind: "fader", Unique: 150}) // never set up on the console
	r := startRack(t, Options{Panels: panels, NodeTimeout: time.Minute})

	first := newPanel(t, 1000, 101)
	first.firmware = 1
	online(t, r, first)
	eventually(t, "state for firmware 1", func() bool { return first.last(1107) != nil })

	bare := newPanel(t, 1000, 150)
	online(t, r, bare)
	meters := newPanel(t, 1003, 301)
	online(t, r, meters)
	r.Change(2, func(m *Module) { m.Meter = -12 })
	eventually(t, "level of module 2", func() bool {
		return bytes.Equal(meters.last(1098), mambanet.FloatValue(-12, 2).Data)
	})
	eventually(t, "object information of the meters", func() bool {
		list, _ := meters.objectMessages(learner, getInfo)
		return len(list) >= 136
	})
	if list, _ := bare.objectMessages(engine, setActuator); len(list) != 0 {
		t.Errorf("panel without functions got %d values", len(list))
	}
	noErrors(t, r)

	list := r.Panels()
	if p := list[0]; p.Title != "Modules 1-4" || p.Labels[1056] != "PFL" || !p.Configured || p.Firmware != 1 {
		t.Errorf("first panel %+v", p)
	}
	if p := list[3]; p.Title != "Modules 5-8" || p.Configured || len(p.Labels) != 0 {
		t.Errorf("panel that was never set up %+v", p)
	}
}

// The original program also announces a parent node without objects (SurfaceFrm.cpp:536-548).
func TestParentNode(t *testing.T) {
	t.Parallel()
	r := startRack(t, Options{})
	parent := newPanel(t, 1001, 1)
	parent.firmware = 0
	online(t, r, parent)
	r.Change(1, func(m *Module) { m.On = true })
	time.Sleep(100 * time.Millisecond)
	if !ready(r, parent.currentAddress()) {
		t.Error("the parent node is not online any more")
	}
	if list, _ := parent.objectMessages(engine, setActuator); len(list) != 0 {
		t.Errorf("the parent node got %d values", len(list))
	}
	noErrors(t, r)
}

// The address server stores the name a node answers with.
func TestNameInDatabase(t *testing.T) {
	r := startRack(t, Options{})
	other := newPanel(t, 1000, 101)
	other.name = "Modules 1-4"
	online(t, r, other)
	eventually(t, "error about the name", func() bool { return len(r.Errors()) == 1 })
	if got := r.Errors()[0]; !strings.Contains(got, `"Studio fader 101" in the database is replaced by "Modules 1-4"`) {
		t.Errorf("error %q", got)
	}
}

func TestWrongPanels(t *testing.T) {
	r := startRack(t, Options{})
	short := newPanel(t, 1000, 101)
	short.objects = short.objects[:119]
	short.connect(r.Addr())
	short.request()
	eventually(t, "error about the count", func() bool { return len(r.Errors()) > 0 })
	wrong := newPanel(t, 1000, 102)
	wrong.objects[3].name = "Something"
	online(t, r, wrong)
	eventually(t, "error about the name", func() bool { return len(r.Errors()) > 1 })
	got := r.Errors()
	if !strings.Contains(got[0], "has 119 objects, the console expects 120") || !strings.Contains(got[1], "object 1027: name is Something") {
		t.Errorf("errors %q", got)
	}
}

func TestTimeoutDropAndRestart(t *testing.T) {
	t.Parallel()
	r := startRack(t, Options{NodeTimeout: 700 * time.Millisecond, RequestHold: 50 * time.Millisecond})
	c := newPanel(t, 1000, 101)
	online(t, r, c)
	// An answer that is still on its way would make the client known again.
	eventually(t, "end of the start-up", func() bool {
		list, _ := c.objectMessages(learner, getInfo)
		return len(list) >= 120
	})
	time.Sleep(100 * time.Millisecond)
	r.DropConnections()
	if r.Clients() != 0 || len(r.Nodes()) != 1 {
		t.Fatalf("%d clients and %d nodes after a drop, want 0 and 1", r.Clients(), len(r.Nodes()))
	}
	eventually(t, "timeout", func() bool { return len(r.Nodes()) == 0 })

	addr := r.Addr()
	if err := r.Restart(50 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if r.Addr() != addr {
		t.Errorf("address after restart %s, want %s", r.Addr(), addr)
	}
	online(t, r, c)
	if c.currentAddress() != 0x20 {
		t.Errorf("address %08X after restart", c.currentAddress())
	}
}

func TestDemoAndContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err := Start(ctx, Options{Demo: true})
	if err != nil {
		t.Fatal(err)
	}
	fader, level := r.Module(11).Fader(), r.Module(1).Meter
	eventually(t, "movement", func() bool { return r.Module(11).Fader() != fader && r.Module(1).Meter != level })
	cancel()
	eventually(t, "end", func() bool {
		l, err := net.ListenPacket("udp", r.Addr())
		if err == nil {
			l.Close()
		}
		return err == nil
	})
	r.Close() // may be called after the context ended
}

func TestEchoIsNeverHigher(t *testing.T) {
	for _, top := range []float32{0, 10} {
		m := Module{top: top}
		for p := range 1024 {
			m.SetFader(p)
			if got := m.Fader(); got > p || got < p-7 {
				t.Errorf("top %v: position %d comes back as %d", top, p, got)
			}
		}
	}
}

func TestTopOfFader(t *testing.T) {
	tests := []struct {
		name     string
		top      int
		position uint32
		want     string
	}{
		{"0 dB at the top", 0, 1023, "   -0 dB"},
		{"0 dB below the top", 0, 815, "  -10 dB"},
		{"10 dB at the top", 10, 1023, "   10 dB"},
		{"10 dB below the top", 10, 815, "    0 dB"},
		{"closed", 10, 0, " -139 dB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := startRack(t, Options{Top: tt.top})
			if got := r.Panels()[0].Top; got != tt.top {
				t.Errorf("panel list says %d", got)
			}
			c := newPanel(t, 1000, 101)
			online(t, r, c)
			r.ChangeMonitor(func(m *Monitor) { m.Mode = modeLevel })
			// Not the position itself: the start position is also 0.
			c.sensor(1104, mambanet.UintValue(500, 2))
			c.sensor(1104, mambanet.UintValue(tt.position, 2))
			eventually(t, "level "+tt.want, func() bool { return string(c.last(1028)) == tt.want })
		})
	}
	if _, err := Start(t.Context(), Options{Top: 5}); err == nil {
		t.Error("a top of 5 dB was accepted")
	}
}

// The bytes were worked out by hand from codec.c:575-610 and Axum4FBPFrm_2.cpp:151-156.
func TestObjectInformation(t *testing.T) {
	name := append([]byte("Fader 1"), make([]byte, 25)...)
	data := slices.Concat(name, []byte{3, 1, 2, 0, 0, 0x03, 0xFF, 1, 2, 0, 0, 0x03, 0xFF, 0, 0})
	if len(data) != 47 {
		t.Fatal(len(data))
	}
	if wrong := checkInfo(faderObjects()[1104-1024], data); wrong != nil {
		t.Error(wrong)
	}
	data[36+2] = 1
	if wrong := checkInfo(faderObjects()[1104-1024], data); len(wrong) != 1 {
		t.Errorf("changed byte gives %q", wrong)
	}
	for product, want := range map[uint16]int{1000: 120, 1002: 65} {
		if n := len(objectsOf(product, 2)); n != want {
			t.Errorf("product %d has %d objects, want %d", product, n, want)
		}
	}
	if n := len(objectsOf(1003, 8)); n != 136 {
		t.Errorf("meters have %d objects, want 136", n)
	}
	if got := meterObjects()[1096-1024].name; got != "Small meter 1 left dB" {
		t.Errorf("object 1096 is %q", got)
	}
}
