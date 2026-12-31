// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oszuidwest/mambanet-go"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

const (
	// tickEvery is the time between two values of the same fader: 20 per second.
	tickEvery = 50 * time.Millisecond
	// retryMax is the longest wait before connecting again.
	retryMax = 30 * time.Second
)

// limits tells when silence means that the console is gone. UDP has no other sign
// of that.
type limits struct {
	// quiet: after this long without the engine the panels cannot be used, and
	// nothing is sent until it is back. The connection stays.
	quiet time.Duration
	// engine: the engine announces itself every second (mbn.h). This also limits
	// the wait for the first message of any kind.
	engine time.Duration
	// others: every other node, the gateway included, does so every 30 seconds.
	// This is for a console whose engine is not running.
	others time.Duration
	// address: a node can need a third request, 12 seconds after the first. After
	// that no address means that the address server is not there. It does not come
	// back by itself when only the gateway has restarted.
	address time.Duration
	// load: how long a held button waits for its release, once all panels have an
	// address. While the engine is loading a panel it can repeat an old value, and it
	// ignores what we send.
	load time.Duration
	// repeat: a release that the engine has not confirmed is sent again after this
	// long. A second one shortly after the first does nothing, but after 750 ms it
	// counts as the end of a long press (engine.c:2035-2050).
	repeat time.Duration
	// release: how long a button that was pressed when the connection was lost
	// waits for its value, once all panels have an address. Loading follows at once,
	// but not for a panel that has lost its functions.
	release time.Duration
	// program: a node counts as gone after 110 seconds without an address message
	// (mbn.h), so then the other program with our identity has stopped.
	program time.Duration
}

// Config tells which console to use and which panels to be.
type Config struct {
	Address string // host:port of the gateway
	// LocalPort is the UDP port to send from; 0 means any. It must be
	// fixed for a real console. The gateway has 999 places for UDP clients, uses one
	// for every address and port that sends something, never frees it if no node got
	// an address there, and crashes when there is no place left (if_udp.c:285-296).
	LocalPort int
	Panels    []PanelConfig
}

// PanelConfig is one software panel. The console keeps its assignments per kind,
// unique id and firmware version, so these must be the ones known to the console.
type PanelConfig struct {
	Kind     string // "fader" or "monitor"
	Unique   uint16 // unique id, the same as that of the hardware panel
	Firmware byte   // major version
	Title    string // for the page
	// Name is the name of the software panel in the database of the console. The
	// address server asks for it and stores the answer (ap/address/main.c:206-235),
	// so another name would overwrite the one the station chose.
	Name       string
	Configured bool // the console has functions assigned to it
	Top        int  // only passed on in Panel
}

// parentIdentity is the node the website of the console shows the panels under.
var parentIdentity = mambanet.Identity{Manufacturer: 1, Product: 1001, Unique: 1}

func newParent() *mambanet.Node {
	return &mambanet.Node{
		Identity: parentIdentity, Parent: parentIdentity,
		Name: "Surface software", Description: "AXUM Surface software",
	}
}

// node is one panel on the connection.
type node struct {
	mambanet.Node
	panel Panel
	kind  panel.Kind
	// ready tells that the engine has sent a value since the panel got its address.
	// Until it has loaded the panel it ignores everything the panel sends. After a
	// short silence the value can be an old one, see limits.load.
	ready   bool
	values  map[uint16]any
	faders  map[uint16]int  // newest position that still has to be sent
	pressed map[uint16]bool // buttons pressed on this connection
	held    map[uint16]bool // buttons that were pressed when the connection was lost
	// released has the releases that the engine has not confirmed, with the time of the
	// last one.
	released map[uint16]time.Time
}

func (n *node) addressed() bool {
	_, _, ok := n.Address()
	return ok
}

// operation builds the message for an operation of a sensor. UpdateSensor is not for
// this: it keeps the value and gives it when the engine asks for it, and the engine
// takes that answer for an operation of the speaker or phones level (engine.c,
// mSensorDataResponse).
func (n *node) operation(number uint16, value int) (mambanet.Message, error) {
	i := int(number) - mambanet.FirstObject
	if i < 0 || i >= len(n.Objects) {
		return mambanet.Message{}, fmt.Errorf("object %d does not exist", number)
	}
	var v mambanet.Value
	switch r := n.Objects[i].Sensor; r.Type {
	case mambanet.State:
		v = mambanet.StateValue(uint32(value), r.Size)
	case mambanet.Uint:
		v = mambanet.UintValue(uint32(value), r.Size)
	case mambanet.Sint:
		v = mambanet.SintValue(int32(value), r.Size)
	}
	return n.SensorMessage(number, v) // refuses what does not fit the sensor
}

// Bridge implements Surface for a real console.
type Bridge struct {
	address   string
	localPort int
	log       *slog.Logger
	wake      chan struct{} // there is something in out

	// Fields so that tests can be quick.
	retryFirst time.Duration
	limits     limits

	panels []Panel

	mu     sync.Mutex
	parent *mambanet.Node
	nodes  []*node // the configured panels

	// About the current connection.
	connected bool
	contact   bool      // the console has sent something
	reached   bool      // Rack has been true
	heard     time.Time // last message, or the start of the connection
	engine    time.Time // last announcement of the engine, zero before the first
	asking    time.Time // since when the console leaves a request for an address open
	late      bool      // that takes too long
	missing   time.Time // last moment at which a panel had no address
	quiet     bool      // the engine is silent, but not yet for limits.engine

	failed      bool      // the last attempt or connection failed, and no contact since
	warned      bool      // in the log that addresses are late, since there last were any
	other       time.Time // last sign of another program with our identity, or zero
	state       State
	out         []mambanet.Message
	subscribers map[*subscriber]bool
}

var _ Surface = (*Bridge)(nil)

// New makes the bridge; nothing is sent before Run. The panels get the numbers 1, 2
// and so on in the order of config.Panels.
//
// A panel that is not configured is in Panels but never announced, because the
// console stores every node it hears and has nothing to tell to this one. A panel
// this program has no object table for is left out, and its number stays unused.
func New(config Config, logger *slog.Logger) (*Bridge, error) {
	b := &Bridge{
		address: config.Address, localPort: config.LocalPort, log: logger, wake: make(chan struct{}, 1),
		retryFirst:  time.Second,
		limits:      limits{quiet: 4 * time.Second, engine: 10 * time.Second, others: 65 * time.Second, address: 15 * time.Second, load: 2 * time.Second, repeat: 250 * time.Millisecond, release: 10 * time.Second, program: 110 * time.Second},
		parent:      newParent(),
		subscribers: map[*subscriber]bool{},
	}
	if config.Address == "" {
		return nil, errors.New("console address is missing")
	}
	for i, p := range config.Panels {
		kind, ok := panel.Lookup(p.Kind, p.Firmware)
		if !ok {
			logger.Warn("panel left out, no object table for it", "panel", i+1, "kind", p.Kind, "firmware", p.Firmware)
			continue
		}
		n := newNode(i+1, p, kind)
		b.panels = append(b.panels, n.panel)
		if !p.Configured {
			logger.Info("panel is not set up on the console", "panel", i+1, "title", p.Title)
			continue
		}
		if p.Unique == 0 {
			return nil, fmt.Errorf("panel %d (%s) has no unique id", i+1, p.Title)
		}
		if slices.ContainsFunc(b.nodes, func(o *node) bool { return o.Identity == n.Identity }) {
			return nil, fmt.Errorf("panel %d (%s) is in the list twice", i+1, p.Title)
		}
		n.OnActuator = func(number uint16, v mambanet.Value) { b.actuator(n, number, v) }
		b.nodes = append(b.nodes, n)
	}
	if len(b.nodes) == 0 {
		logger.Error("no panel is set up on the console, so there is nothing to connect for")
		b.state.Problem = problemNoPanels
	}
	return b, nil
}

func newNode(number int, p PanelConfig, kind panel.Kind) *node {
	return &node{
		panel:  Panel{N: number, Kind: p.Kind, Title: p.Title, Configured: p.Configured, Top: p.Top},
		kind:   kind,
		values: map[uint16]any{}, faders: map[uint16]int{}, pressed: map[uint16]bool{}, held: map[uint16]bool{},
		released: map[uint16]time.Time{},
		Identity: mambanet.Identity{Manufacturer: 1, Product: kind.Product, Unique: p.Unique},
		Parent:   parentIdentity, Description: kind.Description, Name: cmp.Or(p.Name, p.Title),
		Firmware: p.Firmware, Objects: kind.Objects,
	}
}

// Panels implements Surface.
func (b *Bridge) Panels() []Panel { return slices.Clone(b.panels) }

// Run keeps the connection open until ctx ends, and then releases the pressed buttons.
// Without a configured panel it does not connect at all.
func (b *Bridge) Run(ctx context.Context) {
	if len(b.nodes) == 0 {
		<-ctx.Done()
		return
	}
	wait := b.retryFirst
	level := slog.LevelWarn
	for {
		reached, err := b.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if reached {
			wait, level = b.retryFirst, slog.LevelWarn
		}
		b.log.Log(ctx, level, "no connection with the console", "address", b.address, "error", err, "retry", wait)
		level = slog.LevelDebug // one line per outage
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMax)
	}
}

// connect runs one connection to its end. reached tells whether a panel worked.
func (b *Bridge) connect(ctx context.Context) (reached bool, err error) {
	c, err := dial(ctx, b.address, b.localPort)
	if err == nil {
		b.mu.Lock()
		b.connected, b.contact, b.reached = true, false, false
		b.heard, b.engine = time.Now(), time.Time{}
		b.asking, b.late, b.quiet = b.heard, false, false
		b.mu.Unlock()
		err = b.serve(ctx, c)
		defer c.close()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	reached = b.connected && b.reached
	b.connected, b.failed = false, true
	b.register()
	return reached, err
}

func (b *Bridge) serve(ctx context.Context, c *connection) error {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			for _, n := range b.nodes {
				b.release(n)
			}
			b.mu.Unlock()
			return c.send(b.outgoing())
		case messages, ok := <-c.received:
			if !ok {
				return c.err
			}
			b.mu.Lock()
			for _, m := range messages {
				b.handle(m, time.Now())
			}
			b.mu.Unlock()
		case <-ticker.C:
			b.mu.Lock()
			err := b.tick(time.Now())
			b.mu.Unlock()
			if err != nil {
				return err
			}
		case <-b.wake:
		}
		if err := c.send(b.outgoing()); err != nil {
			return err
		}
	}
}

func (b *Bridge) outgoing() []mambanet.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.out
	b.out = nil
	return out
}

// The methods below need the mutex.

// all returns the parent and the panels.
func (b *Bridge) all() []*mambanet.Node {
	list := []*mambanet.Node{b.parent}
	for _, n := range b.nodes {
		list = append(list, &n.Node)
	}
	return list
}

// register starts again without addresses. The next tick announces every node as
// invalid, so the engine forgets it and sends its full state once it is back. The
// address server ignores a request within 5 seconds of the last message of that
// node. Such a request still does the first part, and the next one follows after 6
// seconds. That second one is also needed when this happens within one UDP
// connection: the gateway forgets a client together with its last node, so the
// answer to the first request gets lost (udp_free_addr).
func (b *Bridge) register() {
	b.out = nil
	for _, n := range b.all() {
		n.Reset()
	}
	b.refresh()
}

func (b *Bridge) handle(m mambanet.Message, now time.Time) {
	if !b.contact {
		b.log.Info("in contact with the console", "address", b.address)
	}
	b.contact, b.failed, b.heard = true, false, now
	if m.Ack {
		for _, n := range b.nodes {
			if address, _, ok := n.Address(); ok && m.To == address {
				delete(n.released, uint16(m.ID))
			}
		}
	}
	if m.Type == mambanet.TypeAddress {
		a, err := mambanet.ParseAddress(m.Data)
		if err == nil && a.Action == mambanet.AddressInfo {
			b.announced(a, now)
			return
		}
	}
	for _, n := range b.all() {
		replies, err := n.Handle(m, now)
		if err != nil {
			b.log.Warn("invalid message from the console", "from", m.From, "error", err)
		}
		b.out = append(b.out, replies...)
	}
	b.checkAddresses(now)
}

// announced looks at the announcement of a node. The gateway never sends our own
// messages back, so one with our identity comes from another program.
func (b *Bridge) announced(a mambanet.AddressMessage, now time.Time) {
	if a.Services&mambanet.ServiceEngine != 0 {
		b.engine = now
	}
	ours := func(n *mambanet.Node) bool { return n.Identity == a.Identity }
	if !slices.ContainsFunc(b.all(), ours) {
		b.refresh()
		return
	}
	if b.other.IsZero() {
		b.log.Error("another program uses our panels, operating stopped", "product", a.Product, "unique", a.Unique)
		for _, n := range b.nodes {
			b.release(n)
			clear(n.faders)
		}
	}
	b.other = now
	b.refresh()
}

// silent tells whether it has been quiet for so long that the console must be gone.
func (b *Bridge) silent(now time.Time) bool {
	quiet := now.Sub(b.heard)
	return quiet > b.limits.others ||
		!b.contact && quiet > b.limits.engine ||
		!b.engine.IsZero() && now.Sub(b.engine) > b.limits.engine
}

// tick does what depends on time. It fails when the console is gone.
func (b *Bridge) tick(now time.Time) error {
	if b.silent(now) {
		return errors.New("console is silent")
	}
	if !b.other.IsZero() && now.Sub(b.other) > b.limits.program {
		b.log.Info("the other program is gone")
		b.other = time.Time{}
		b.register() // it received part of what was meant for us
	}
	b.checkEngine(now)
	b.checkAddresses(now)
	if !b.quiet {
		for _, n := range b.all() {
			b.out = append(b.out, n.Tick(now)...)
		}
	}
	for _, n := range b.nodes {
		b.releaseHeld(n, b.heard.Sub(b.missing), now) // not in a new silence
		b.releaseAgain(n, now)
		for _, number := range slices.Sorted(maps.Keys(n.faders)) {
			b.send(n, number, n.faders[number])
		}
		clear(n.faders)
	}
	return nil
}

// checkEngine notices a silence of the engine. Afterwards all panels ask for an address
// again, because the engine sends a value only when it changes or when it loads the
// panel, and does not repeat a lost fader position. The parent keeps its address, or the
// gateway would forget us and the first answers would get lost.
//
// Only panels in use count, and only from the moment they all had an address: while they
// ask for one the gateway can have forgotten us, and then only the next request ends the
// silence.
func (b *Bridge) checkEngine(now time.Time) {
	silent := now.Sub(b.engine) > b.limits.quiet
	switch {
	case b.quiet && !silent:
		b.quiet = false
		b.log.Info("the engine of the console is back")
	case b.state.Rack && silent && !b.engine.IsZero() && now.Sub(b.missing) > b.limits.quiet:
		b.quiet = true
		b.log.Warn("the engine of the console is silent, operating stopped")
		for _, n := range b.nodes {
			n.Reset()
		}
	}
}

// checkAddresses notices that the console answers but gives no addresses.
func (b *Bridge) checkAddresses(now time.Time) {
	missing := slices.ContainsFunc(b.nodes, func(n *node) bool { return !n.addressed() })
	if missing {
		b.missing = now
	}
	if !missing || !b.contact {
		b.asking = now
	}
	b.late = now.Sub(b.asking) > b.limits.address
	if b.late && !b.warned {
		b.warned = true
		b.log.Warn("the console gives the panels no address, part of its software may have stopped", "address", b.address)
	}
	b.refresh()
}

// refresh works out the state and tells the subscribers when it changed. One loaded
// panel is enough, because another one may never get a value.
func (b *Bridge) refresh() {
	addressed, loaded := true, false
	for _, n := range b.nodes {
		if !n.addressed() {
			addressed, n.ready = false, false
			clear(n.values)
			clear(n.faders)
			maps.Copy(n.held, n.pressed)
			for number := range n.released {
				n.held[number] = true
			}
			clear(n.pressed)
			clear(n.released)
		}
		loaded = loaded || n.ready
	}
	if addressed {
		b.warned = false
	}
	s := State{Rack: b.connected && addressed && loaded && !b.quiet && b.other.IsZero()}
	switch {
	case b.failed || b.quiet:
		s.Problem = problemNoConnection
	case !b.other.IsZero():
		s.Problem = problemOtherProgram
	case !addressed && b.late:
		s.Problem = problemNoAddress
	case addressed && !loaded:
		s.Problem = problemLoading
	}
	if s == b.state {
		return
	}
	var updates []Update
	if s.Problem == problemLoading {
		b.log.Info("all panels have an address, waiting for the console to load them")
	}
	if s.Rack && !b.state.Rack {
		b.reached = true
		b.log.Info("the panels can be used")
		updates = b.known()
	}
	b.state = s
	b.publish(updates)
}

func (b *Bridge) publish(updates []Update) {
	for s := range b.subscribers {
		s.add(b.state, updates)
	}
}

func (b *Bridge) known() []Update {
	var list []Update
	for _, n := range b.nodes {
		for _, number := range slices.Sorted(maps.Keys(n.values)) {
			list = append(list, Update{n.panel.N, number, n.values[number]})
		}
	}
	return list
}

// actuator receives a value from the console.
func (b *Bridge) actuator(n *node, number uint16, v mambanet.Value) {
	n.ready = true
	if n.kind.Private(number) {
		return
	}
	value, err := decode(v)
	if err != nil {
		return
	}
	// The engine can send 14 for a lamp that is on: the result of strcmp (db.c:546).
	if a := n.Objects[number-mambanet.FirstObject].Actuator; a.Type == mambanet.State && a.Max == 1 && value != 0.0 {
		value = 1.0
	}
	n.values[number] = value
	if value == 0.0 {
		delete(n.held, number)
	}
	if b.state.Rack {
		b.publish([]Update{{n.panel.N, number, value}})
	}
}

// decode turns a value into a float64 or a string. The LED bar becomes a number too.
func decode(v mambanet.Value) (any, error) {
	switch v.Type {
	case mambanet.Octets:
		line, _, _ := bytes.Cut(v.Data, []byte{0})
		var s strings.Builder
		for _, c := range line {
			s.WriteRune(rune(c)) // Latin-1
		}
		return strings.TrimSpace(s.String()), nil
	case mambanet.Bits:
		v.Type = mambanet.Uint
	}
	return v.Number()
}

// release lets go of every button of n that was pressed on this connection.
//
// A release that the engine saw no press for is dangerous: it counts as the end of a
// long press and switches an on/off button (engine.c:2035-2050), so after a restart
// of the engine it can put a module on air. A button that was pressed when the
// connection was lost is therefore released only when the engine says that this
// button is still on (see releaseHeld). Then the release switches it off, unless
// somebody presses that button on the console at the same moment.
func (b *Bridge) release(n *node) {
	for _, number := range slices.Sorted(maps.Keys(n.pressed)) {
		b.letGo(n, number, time.Now())
	}
	clear(n.pressed)
}

// letGo sends the release of one button. Its id makes the engine confirm it
// (mbn-lib, object.c:430-435).
func (b *Bridge) letGo(n *node, number uint16, now time.Time) {
	m, err := n.operation(number, 0)
	if err != nil {
		b.log.Error("button not released", "panel", n.panel.N, "object", number, "error", err)
		return
	}
	m.ID = uint32(number)
	n.released[number] = now
	b.queue(m)
}

// releaseAgain repeats the releases that got lost. Not for a button that is off: there
// it could only do harm, see release.
func (b *Bridge) releaseAgain(n *node, now time.Time) {
	for _, number := range slices.Sorted(maps.Keys(n.released)) {
		if n.values[number] == 0.0 {
			delete(n.released, number)
		} else if now.Sub(n.released[number]) >= b.limits.repeat {
			b.letGo(n, number, now)
		}
	}
}

// releaseHeld releases the buttons that were held when the connection was lost and are
// still on. addressed is how long after the last address we heard from the console.
func (b *Bridge) releaseHeld(n *node, addressed time.Duration, now time.Time) {
	if addressed > b.limits.release {
		clear(n.held)
	}
	for _, number := range slices.Sorted(maps.Keys(n.held)) {
		if n.values[number] != nil && addressed > b.limits.load {
			delete(n.held, number)
			b.log.Info("releasing a button that was held when the connection was lost", "panel", n.panel.N, "object", number)
			b.letGo(n, number, now)
		}
	}
}

func (b *Bridge) send(n *node, number uint16, value int) {
	m, err := n.operation(number, value)
	if err != nil {
		b.log.Error("operation not sent", "panel", n.panel.N, "object", number, "error", err)
		return
	}
	b.queue(m)
}

func (b *Bridge) queue(m mambanet.Message) {
	b.out = append(b.out, m)
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Sensor implements Surface. A fader position is sent at the next tick, and then
// only the newest one. Everything else is sent at once and in order. A button that
// already has the given state is not sent again.
func (b *Bridge) Sensor(panel int, object uint16, value float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.IndexFunc(b.nodes, func(n *node) bool { return n.panel.N == panel })
	if i < 0 {
		return fmt.Errorf("panel %d does not exist or is not set up", panel)
	}
	n := b.nodes[i]
	switch {
	case !b.state.Rack:
		return errors.New("the panels cannot be used now")
	case !n.ready:
		return fmt.Errorf("console has not loaded panel %d yet", panel)
	case n.kind.Private(object):
		return fmt.Errorf("object %d cannot be operated", object)
	case value != math.Trunc(value) || math.Abs(value) > math.MaxInt16:
		return fmt.Errorf("value of object %d is not a valid number", object)
	}
	number := int(value)
	m, err := n.operation(object, number)
	if err != nil {
		return err
	}
	switch n.Objects[object-mambanet.FirstObject].Sensor.Type {
	case mambanet.Uint:
		n.faders[object] = number
		return nil
	case mambanet.State:
		if n.pressed[object] == (number == 1) {
			return nil
		}
		// From here on this press counts.
		delete(n.held, object)
		delete(n.released, object)
		if number == 0 {
			delete(n.pressed, object)
			b.letGo(n, object, time.Now())
			return nil
		}
		n.pressed[object] = true
	}
	b.queue(m)
	return nil
}

// Pending tells whether a button can still be on because of us: it was held when a
// connection was lost and waits for its value, see limits.release, or the engine has not
// confirmed its release. Stopping the bridge now would leave that button pressed on the
// console.
func (b *Bridge) Pending() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.nodes, func(n *node) bool { return len(n.held)+len(n.released) > 0 })
}
