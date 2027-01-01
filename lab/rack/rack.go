// SPDX-License-Identifier: GPL-2.0-only

// Package rack is a fake D&R Axum console: gateway, address server, learner and engine in one
// program. It is written from the C sources of the console, to develop, test and demonstrate
// without a real one.
package rack

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/oszuidwest/mambanet-go"
	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

// Options sets up the console. The zero value is four fader panels, a monitor panel and a
// meter panel on a free port of 127.0.0.1, with the times of the real console.
type Options struct {
	Addr        string           // UDP, default 127.0.0.1:0
	Panels      []discover.Panel // default Panels(4, true, true); install fills in what is missing
	Demo        bool             // levels, faders, on/off and a name change by themselves
	Top         int              // level at the top of the faders in dB: 0 or 10
	NoHardware  bool             // hardware panels are off: the console asks for knob positions
	NodeTimeout time.Duration    // a silent node counts as gone after this, default 110 s
	RequestHold time.Duration    // repeated address requests are ignored this long, default 5 s
	RepeatEvery time.Duration    // unconfirmed messages are repeated this often, default 1 s
	Log         func(Event)      // called for every event; must not call the Rack
}

// Event is something that happened. Error is set for everything the real console rejects or
// loses, and for values that are out of range.
type Event struct {
	Time  time.Time
	Error bool
	Text  string
}

// Node is a node with a valid address. Ready means that the engine accepted its objects and
// has sent it the current state.
type Node struct {
	mambanet.Identity
	Address uint32
	Ready   bool
}

// Rack is a running fake console. All methods can be used from any goroutine.
type Rack struct {
	opt     Options
	quit    chan struct{}
	unwatch func() bool // stops watching the context
	wg      sync.WaitGroup

	mu       sync.Mutex
	socket   *net.UDPConn
	cut      bool             // see CutNetwork
	clients  []netip.AddrPort // the zero value is a free place
	places   []*place
	frame    []byte // the gateway has one buffer for all clients (if_udp.c:253)
	stations []*station
	database map[mambanet.Identity]*record
	nodes    []*node            // in the order in which they came online
	replies  []mambanet.Message // from the address server, sent at the next tick
	pings    int
	pingAt   time.Time
	askAt    time.Time
	errors   []string

	modules     [32]Module
	monitor     Monitor
	modeSince   time.Time
	presetSince time.Time
	demoAt      time.Time
	demoStep    int
}

// Start returns as soon as the console listens. It stops when ctx ends or Close is called.
func Start(ctx context.Context, o Options) (*Rack, error) {
	setDefault := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	setDefault(&o.NodeTimeout, 110*time.Second)
	setDefault(&o.RequestHold, 5*time.Second)
	setDefault(&o.RepeatEvery, time.Second)
	if o.Addr == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.Panels == nil {
		o.Panels = Panels(4, true, true)
	}
	o.Panels = slices.Clone(o.Panels)
	r := &Rack{opt: o, quit: make(chan struct{}), database: map[mambanet.Identity]*record{}}
	if err := r.install(); err != nil {
		return nil, err
	}
	socket, err := listen(o.Addr)
	if err != nil {
		return nil, err
	}
	r.powerOn(socket)
	r.wg.Go(r.run)
	r.unwatch = context.AfterFunc(ctx, r.stop)
	return r, nil
}

// install puts the panels in the console's database.
func (r *Rack) install() error {
	if r.opt.Top != 0 && r.opt.Top != 10 {
		return fmt.Errorf("top of the faders is %d dB, must be 0 or 10", r.opt.Top)
	}
	faders := 0
	for i := range r.opt.Panels {
		p := &r.opt.Panels[i]
		first, title, firmware := 0, "Monitor", byte(2)
		switch p.Kind {
		case "fader":
			first, title = faders*4, fmt.Sprintf("Modules %d-%d", faders*4+1, faders*4+4)
			faders++
		case "meter":
			title, firmware = "Meters", 8
		}
		if p.Title == "" {
			p.Title = title
		}
		if p.Name == "" {
			p.Name = fmt.Sprintf("Studio %s %d", p.Kind, p.Unique)
		}
		if p.Firmware == 0 {
			p.Firmware = firmware
		}
		kind, ok := panel.Lookup(p.Kind, p.Firmware)
		id := mambanet.Identity{Manufacturer: 1, Product: kind.Product, Unique: p.Unique}
		switch {
		case !ok:
			return fmt.Errorf("panel %d: no table for kind %q with firmware %d", i+1, p.Kind, p.Firmware)
		case p.Unique == 0 || r.database[id] != nil:
			return fmt.Errorf("panel %d: unique id %d is zero or used twice", i+1, p.Unique)
		case faders > 8:
			return errors.New("more than 8 fader panels")
		}
		rec := &record{panel: p.Kind, firmware: p.Firmware, functions: map[uint16]function{}}
		r.database[id] = rec
		p.Labels, p.Top = map[uint16]string{}, r.opt.Top
		if !p.Configured {
			continue // the station never used this panel: it gets a new address
		}
		rec.name = p.Name
		rec.address = uint32(0x20 + i)
		for n := range kind.Objects {
			number := uint16(1024 + n)
			f := functionOf(p.Kind, first, number)
			if f.kind == none {
				continue
			}
			rec.functions[number] = f
			if s := buttonText(f, number); s != "" {
				p.Labels[number] = s
			}
		}
	}
	return nil
}

func listen(addr string) (*net.UDPConn, error) {
	socket, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	return socket.(*net.UDPConn), nil
}

// powerOn starts everything with an empty state. Only the address database survives a restart.
func (r *Rack) powerOn(socket *net.UDPConn) {
	now := time.Now()
	r.socket = socket
	r.clients = make([]netip.AddrPort, 999) // if_udp.c:52 and 303
	r.places, r.frame, r.nodes, r.replies = nil, nil, nil, nil
	r.stations = []*station{
		{address: addressServer, id: mambanet.Identity{Manufacturer: 1, Product: 15, Unique: 1}, services: 0x81, every: 30 * time.Second},
		{address: engine, id: mambanet.Identity{Manufacturer: 1, Product: 14, Unique: 1}, services: 0x82, every: time.Second},
		{address: learner, id: mambanet.Identity{Manufacturer: 1, Product: 16, Unique: 1}, services: 0x80, every: 30 * time.Second},
		{address: gateway, id: mambanet.Identity{Manufacturer: 1, Product: 13, Unique: 1}, services: 0x80, every: 30 * time.Second},
	}
	r.modules, r.monitor = startModules(r.opt.Top), startMonitor()
	r.presetSince, r.modeSince = time.Time{}, time.Time{}
	r.pings, r.pingAt = 6, now
	if r.opt.Demo {
		for _, i := range []int{0, 4, 8, 9, 10, 11, 12} {
			r.modules[i].On = true
			r.modules[i].SetFader(815)
		}
	}
	r.wg.Go(func() { r.read(socket) })
}

// Addr is the UDP address the console listens on.
func (r *Rack) Addr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.socket.LocalAddr().String()
}

// Panels returns what the console's database knows about its panels.
func (r *Rack) Panels() []discover.Panel {
	list := slices.Clone(r.opt.Panels) // does not change after Start
	for i := range list {
		list[i].Labels = maps.Clone(list[i].Labels)
	}
	return list
}

// Close stops the console and waits until everything has ended.
func (r *Rack) Close() {
	r.unwatch()
	r.stop()
	r.wg.Wait()
}

func (r *Rack) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.stopped() {
		close(r.quit)
		_ = r.socket.Close()
	}
}

func (r *Rack) stopped() bool {
	select {
	case <-r.quit:
		return true
	default:
		return false
	}
}

// Restart switches the console off, waits, and starts it on the same port with closed faders.
// It returns when the console listens again.
func (r *Rack) Restart(down time.Duration) error {
	r.mu.Lock()
	if r.stopped() {
		r.mu.Unlock()
		return net.ErrClosed
	}
	addr := r.socket.LocalAddr().String()
	r.event(false, "console switched off")
	_ = r.socket.Close()
	r.clients, r.places, r.nodes, r.stations, r.replies = nil, nil, nil, nil, nil
	r.mu.Unlock()

	select {
	case <-time.After(down):
	case <-r.quit:
		return net.ErrClosed
	}
	socket, err := listen(addr)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped() {
		_ = socket.Close()
		return net.ErrClosed
	}
	r.powerOn(socket)
	r.event(false, "console switched on")
	return nil
}

// CutNetwork loses every message in both directions until it is called with false. The console
// itself goes on.
func (r *Rack) CutNetwork(cut bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cut = cut
}

// DropConnections forgets all clients, as after a restart of only the gateway. The engine keeps
// all nodes until their time is up. A client gets messages again after its next message.
func (r *Rack) DropConnections() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.places = nil
	clear(r.clients)
}

// Clients is the number of clients the gateway remembers.
func (r *Rack) Clients() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.clients {
		if c.IsValid() {
			n++
		}
	}
	return n
}

// Nodes returns the valid nodes, in the order in which they came online.
func (r *Rack) Nodes() []Node {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []Node
	for _, n := range r.nodes {
		list = append(list, Node{n.id, n.address, n.ready})
	}
	return list
}

// Errors returns everything that went wrong so far, at most the first 1000.
func (r *Rack) Errors() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.errors)
}

// Module returns the state of a module, counted from 1 to 32.
func (r *Rack) Module(n int) Module {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.modules[n-1]
}

// Monitor returns the state of the monitor panel.
func (r *Rack) Monitor() Monitor {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.monitor
}

// Change changes a module, as if somebody touched the hardware, and sends what is different.
func (r *Rack) Change(module int, f func(*Module)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f(&r.modules[module-1])
	r.push()
}

// ChangeMonitor changes the monitor section and sends what is different.
func (r *Rack) ChangeMonitor(f func(*Monitor)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	mode := r.monitor.Mode
	f(&r.monitor)
	if r.monitor.Mode != mode {
		r.modeSince = time.Now() // a control mode ends by itself after 10 seconds
	}
	r.push()
}

// event must be called with the lock held.
func (r *Rack) event(isError bool, format string, args ...any) {
	e := Event{time.Now(), isError, fmt.Sprintf(format, args...)}
	if isError && len(r.errors) < 1000 {
		r.errors = append(r.errors, e.Text)
	}
	if r.opt.Log != nil {
		r.opt.Log(e)
	}
}

// run does everything that depends on time.
func (r *Rack) run() {
	tick := time.NewTicker(10 * time.Millisecond) // the engine timer runs at 100 Hz
	defer tick.Stop()
	for {
		select {
		case <-r.quit:
			return
		case <-tick.C:
		}
		r.mu.Lock()
		now := time.Now()
		for _, m := range r.replies {
			r.route(m)
		}
		r.replies = nil
		r.expire(now)
		r.announce(now)
		r.repeat(now)
		if now.After(r.askAt) {
			r.askAt = now.Add(60 * time.Millisecond)
			r.ask()
		}
		r.timers(now)
		if r.opt.Demo && now.After(r.demoAt) {
			r.demoAt = now.Add(100 * time.Millisecond)
			r.demo()
		}
		r.mu.Unlock()
	}
}

// demo moves the levels of all open modules and the faders of modules 11 and 12, switches
// module 10 every 8 seconds and changes the name of module 16 every 5 seconds.
func (r *Rack) demo() {
	r.demoStep++
	t := float64(r.demoStep) / 10 // seconds
	for i := range r.modules[:16] {
		m := &r.modules[i]
		if i == 10 || i == 11 {
			m.SetFader(int(560 + 300*math.Sin(t/3+float64(i))))
		}
		if i == 9 && r.demoStep%80 == 0 {
			m.On = !m.On
		}
		m.Meter = meterOff
		if m.On && m.Level > -80 {
			phase := float64(i) * 1.7
			m.Meter = max(meterOff, m.Level/2-14+float32(8*math.Sin(t*5+phase)+6*math.Sin(t*13+phase)))
		}
		m.Signal, m.Peak = m.Meter > -40, m.Meter > -2
	}
	names := []string{"News", "Weather", "Traffic"}
	r.modules[15].Name = names[r.demoStep/50%len(names)]
	r.push()
}
