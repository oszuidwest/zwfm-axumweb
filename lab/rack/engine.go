// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"slices"
	"strings"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

// Addresses of the programs on the console.
const (
	addressServer = 1
	engine        = 2
	learner       = 3
	gateway       = 4
)

// Actions of an address message.
const (
	addressInfo     = 0
	addressPing     = 1
	addressResponse = 2
)

const valid = 0x80 // bit in the services of a node with a valid address

// Actions of an object message.
const (
	getInfo        = 0
	infoAnswer     = 1
	getSensor      = 32
	sensorAnswer   = 33
	sensorChanged  = 34
	getActuator    = 64
	actuatorAnswer = 65
	setActuator    = 66
)

// momentary is the console's rule for buttons: held at least this long, a button switches back
// when it is released. It is on unless "auto momentary" is off in the console's settings.
const momentary = 750 * time.Millisecond

// station is a program on the console with its own address.
type station struct {
	address  uint32
	id       mambanet.Identity
	services byte
	every    time.Duration // between announcements
	next     time.Time
	queue    []*pending
}

// pending is a message that has not been confirmed.
type pending struct {
	m     mambanet.Message
	o     mambanet.ObjectMessage
	times int
	next  time.Time
}

// record is a row in the console's database.
type record struct {
	address   uint32 // 0: never seen
	seen      time.Time
	name      string // empty if unknown
	named     bool   // asked for since the start
	panel     string
	firmware  byte
	functions map[uint16]function
}

// node is a valid node as the programs behind the gateway see it.
type node struct {
	id       mambanet.Identity
	address  uint32
	seen     time.Time
	rec      *record
	firmware int // -1 until known, and so is count
	count    int
	objects  []object // the console's table
	rejected bool
	ready    bool
	learned  int                  // the learner has asked for this many objects
	sent     map[uint16]string    // last value per object
	changed  map[uint16]time.Time // last operation per object
}

func (r *Rack) station(address uint32) *station {
	for _, s := range r.stations {
		if s.address == address {
			return s
		}
	}
	return nil
}

func (r *Rack) node(address uint32) *node {
	for _, n := range r.nodes {
		if n.address == address {
			return n
		}
	}
	return nil
}

func broadcast(from uint32, a mambanet.AddressMessage) mambanet.Message {
	data, _ := a.MarshalBinary() // never fails
	return mambanet.Message{To: mambanet.Broadcast, From: from, Data: data}
}

// send sends an object message from a station. With ack it is repeated until it is confirmed.
func (r *Rack) send(from, to uint32, o mambanet.ObjectMessage, ack bool) {
	b, err := o.MarshalBinary()
	if err != nil {
		r.event(true, "object %d: %v", o.Number, err)
		return
	}
	s := r.station(from)
	m := mambanet.Message{To: to, From: from, Type: mambanet.TypeObject, Data: b}
	if ack {
		// An older message for the same object is dropped, but still counts for the new id
		// (mbn.c:434-484).
		m.ID = 1
		for _, p := range s.queue {
			m.ID = max(m.ID, p.m.ID+1)
		}
		s.queue = slices.DeleteFunc(s.queue, func(p *pending) bool {
			return p.m.To == to && p.o.Number == o.Number && p.o.Action == o.Action
		})
		s.queue = append(s.queue, &pending{m, o, 1, time.Now().Add(r.opt.RepeatEvery)})
	}
	r.route(m)
}

// repeat sends unconfirmed messages again, 15 times in all.
func (r *Rack) repeat(now time.Time) {
	for _, s := range r.stations {
		s.queue = slices.DeleteFunc(s.queue, func(p *pending) bool {
			if now.Before(p.next) {
				return false
			}
			if p.times == 15 {
				r.event(r.node(p.m.To) != nil, "%08X did not confirm object %d after 15 times", p.m.To, p.o.Number)
				return true
			}
			p.times++
			p.next = now.Add(r.opt.RepeatEvery)
			r.route(p.m)
			return false
		})
	}
}

func (r *Rack) announce(now time.Time) {
	for _, s := range r.stations {
		if now.After(s.next) {
			s.next = now.Add(s.every)
			a := mambanet.AddressMessage{Identity: s.id, Action: addressInfo, Address: s.address, Services: s.services}
			r.route(broadcast(s.address, a))
		}
	}
	// After a start the engine asks everybody to announce themselves, six times.
	if len(r.stations) > 0 && r.pings > 0 && now.After(r.pingAt) {
		r.pings--
		r.pingAt = now.Add(5 * time.Second)
		r.route(broadcast(engine, mambanet.AddressMessage{Action: addressPing}))
	}
}

// expire removes nodes that have been silent too long.
func (r *Rack) expire(now time.Time) {
	for _, p := range slices.Clone(r.places) {
		if now.Sub(p.seen) > r.opt.NodeTimeout {
			r.forget(p)
		}
	}
	r.nodes = slices.DeleteFunc(r.nodes, func(n *node) bool {
		gone := now.Sub(n.seen) > r.opt.NodeTimeout
		if gone {
			r.event(false, "%08X has been silent too long and is gone", n.address)
		}
		return gone
	})
}

// addressMessage is the address server (ap/address/main.c).
func (r *Rack) addressMessage(a mambanet.AddressMessage) {
	now := time.Now()
	switch a.Action {
	case addressPing:
		same := func(asked, have uint32) bool { return asked == 0 || asked == have }
		for _, s := range r.stations {
			if same(uint32(a.Manufacturer), uint32(s.id.Manufacturer)) && same(uint32(a.Product), uint32(s.id.Product)) &&
				same(uint32(a.Unique), uint32(s.id.Unique)) && same(a.Address, s.address) {
				s.next = time.Time{}
			}
		}
		return
	case addressResponse:
		r.event(true, "%v sent an address response; only the console does that", a.Identity)
		return
	}
	if a.Manufacturer == 0 || a.Product == 0 || a.Unique == 0 {
		r.event(true, "announcement with an incomplete identity %v", a.Identity)
		return
	}
	rec := r.database[a.Identity]
	if a.Services&valid == 0 || a.Address == 0 {
		r.nodes = slices.DeleteFunc(r.nodes, func(n *node) bool { return n.id == a.Identity })
		r.request(a, rec, now)
		return
	}

	owner := r.owner(a.Address)
	if rec == nil && owner == nil && r.station(a.Address) == nil { // it brings its own address
		rec = &record{address: a.Address}
		r.database[a.Identity] = rec
	}
	if rec == nil || rec.address != a.Address {
		r.event(true, "%v announces address %08X, which is not its address", a.Identity, a.Address)
		r.reply(a, 0)
		return
	}
	rec.seen = now
	for _, n := range r.nodes {
		if n.id == a.Identity {
			n.seen = now
			return
		}
	}
	n := &node{id: a.Identity, address: a.Address, seen: now, rec: rec, firmware: -1, count: -1,
		sent: map[uint16]string{}, changed: map[uint16]time.Time{}}
	r.nodes = append(r.nodes, n)
	r.event(false, "%v is online at %08X", a.Identity, a.Address)
	if !rec.named {
		r.send(addressServer, n.address, mambanet.ObjectMessage{Number: 1, Action: getActuator}, true)
		r.send(addressServer, n.address, mambanet.ObjectMessage{Number: 15, Action: getSensor}, true)
	}
	r.send(addressServer, n.address, mambanet.ObjectMessage{Number: 7, Action: getSensor}, true)
	r.send(learner, n.address, mambanet.ObjectMessage{Number: 7, Action: getSensor}, true)
	r.send(learner, n.address, mambanet.ObjectMessage{Number: 13, Action: getSensor}, true)
}

func (r *Rack) owner(address uint32) *record {
	for _, rec := range r.database {
		if rec.address == address {
			return rec
		}
	}
	return nil
}

// request answers a node without a valid address.
func (r *Rack) request(a mambanet.AddressMessage, rec *record, now time.Time) {
	switch {
	case rec == nil || rec.address == 0:
		if rec == nil {
			rec = &record{}
			r.database[a.Identity] = rec
		}
		rec.address = 1
		for r.station(rec.address) != nil || r.taken(rec) {
			rec.address++
		}
		r.event(false, "%v gets the new address %08X", a.Identity, rec.address)
	case now.Sub(rec.seen) <= r.opt.RequestHold: // a request does not count as seen
		r.event(false, "address request of %v ignored: last seen %d ms ago", a.Identity, now.Sub(rec.seen).Milliseconds())
		return
	default:
		r.event(false, "%v gets its address %08X", a.Identity, rec.address)
	}
	rec.seen = now
	r.reply(a, rec.address)
}

func (r *Rack) taken(rec *record) bool {
	for _, other := range r.database {
		if other != rec && other.address == rec.address {
			return true
		}
	}
	return false
}

// reply waits for the next tick. On the console the address server is another program: the
// gateway is done with the request before the reply comes.
func (r *Rack) reply(a mambanet.AddressMessage, address uint32) {
	a.Action, a.Address, a.Engine, a.Services = addressResponse, address, 0, a.Services|valid
	if address == 0 { // the node loses its address (ap/address/main.c:48)
		a.Services &^= valid
	}
	r.replies = append(r.replies, broadcast(addressServer, a))
}

// ask is the engine's walk over new nodes: every 60 ms one question, first object 7 and then
// 13, without message id, until there is an answer.
func (r *Rack) ask() {
	for _, n := range r.nodes {
		switch {
		case n.firmware < 0:
			r.send(engine, n.address, mambanet.ObjectMessage{Number: 7, Action: getSensor}, false)
			return
		case n.count < 0:
			r.send(engine, n.address, mambanet.ObjectMessage{Number: 13, Action: getSensor}, false)
			return
		case !n.ready && !n.rejected:
			r.load(n)
			return
		}
	}
}

// load compares a node with the console's tables and sends it the current state.
func (r *Rack) load(n *node) {
	n.objects = objectsOf(n.id.Product, byte(n.firmware))
	switch {
	case n.objects == nil:
		n.rejected = true
		r.event(true, "%08X: the console does not know product %d with firmware %d", n.address, n.id.Product, n.firmware)
		return
	case n.count != len(n.objects):
		n.rejected = true
		r.event(true, "%08X has %d objects, the console expects %d", n.address, n.count, len(n.objects))
		return
	}
	n.ready = true
	for range 5 {
		r.learn(n)
	}
	if len(n.rec.functions) > 0 && n.firmware != int(n.rec.firmware) {
		n.rec = &record{address: n.rec.address, named: true} // functions are stored per version
		r.event(true, "%08X has firmware %d, its functions are stored for another version", n.address, n.firmware)
	}
	r.event(false, "%08X is loaded: %d objects, %d with a function", n.address, n.count, len(n.rec.functions))
	for i := range n.objects {
		number := uint16(1024 + i)
		if color, ok := fixedColor(n.rec.panel, number); ok && len(n.rec.functions) > 0 {
			r.send(engine, n.address, mambanet.ObjectMessage{Number: number, Action: setActuator, Value: mambanet.StateValue(color, 1)}, true)
		}
	}
	r.push()
	if r.opt.NoHardware {
		for i, o := range n.objects {
			number := uint16(1024 + i)
			if n.rec.functions[number].kind != none && o.sensor != mambanet.NoData {
				r.send(engine, n.address, mambanet.ObjectMessage{Number: number, Action: getSensor}, true)
			}
		}
	}
}

// learn asks for the next object. A real console only does this for a panel it has never seen.
func (r *Rack) learn(n *node) {
	if n.learned < len(n.objects) {
		r.send(learner, n.address, mambanet.ObjectMessage{Number: uint16(1024 + n.learned), Action: getInfo}, true)
		n.learned++
	}
}

// push sends every value that changed since the last time to all panels that show it, and
// the functions in always even if they did not change.
func (r *Rack) push(always ...function) {
	for _, n := range r.nodes {
		if !n.ready {
			continue
		}
		for i := range n.objects {
			number := uint16(1024 + i)
			f := n.rec.functions[number]
			v := r.valueOf(f)
			if v == nil {
				continue
			}
			last, known := n.sent[number]
			if known && last == string(v.Data) && !slices.Contains(always, f) {
				continue
			}
			n.sent[number] = string(v.Data)
			// Faders and meters go out without a message id: a lost one is not repeated.
			ack := f.kind != level && v.Type != mambanet.Float
			r.send(engine, n.address, mambanet.ObjectMessage{Number: number, Action: setActuator, Value: *v}, ack)
		}
	}
}

// toStation handles an answer or a confirmation.
func (r *Rack) toStation(s *station, m mambanet.Message, o mambanet.ObjectMessage) {
	n := r.node(m.From)
	if n == nil {
		r.event(true, "message from unknown address %08X", m.From)
		return
	}
	if m.Ack {
		i := slices.IndexFunc(s.queue, func(p *pending) bool { return p.m.ID == m.ID })
		if i < 0 {
			return // late, the console ignores it
		}
		p := s.queue[i]
		s.queue = slices.Delete(s.queue, i, i+1) // only the id counts (mbn.c:300-335)
		want := p.o.Action + 1
		if p.o.Action == setActuator {
			want = actuatorAnswer
		}
		if o.Number != p.o.Number || o.Action != want {
			r.event(true, "%08X confirmed message %d with object %d action %d, want object %d action %d", m.From, m.ID, o.Number, o.Action, p.o.Number, want)
			return
		}
	}
	if o.Type == mambanet.Error {
		r.event(true, "%08X answered object %d with an error", m.From, o.Number)
		return
	}
	switch o.Action {
	case infoAnswer:
		r.infoAnswer(n, o)
	case sensorAnswer:
		r.sensorAnswer(s, n, o)
	case actuatorAnswer:
		if o.Number == 1 {
			n.rec.named = true
			if o.Type != mambanet.Octets || len(o.Data) != 32 {
				r.event(true, "%08X: the name is not 32 bytes of text", m.From)
				return
			}
			// The address server stores the answer (ap/address/main.c:206-235).
			name := strings.Trim(string(o.Data), " \x00")
			if n.rec.name != "" && n.rec.name != name {
				r.event(true, "%08X: the name %q in the database is replaced by %q", m.From, n.rec.name, name)
			}
			n.rec.name = name
			return
		}
		if i := int(o.Number) - 1024; i >= 0 && i < len(n.objects) {
			if want := n.objects[i]; o.Type != want.actuator || len(o.Data) != int(want.actuatorSize) {
				r.event(true, "%08X confirmed object %d with type %d and %d bytes, want type %d and %d bytes", m.From, o.Number, o.Type, len(o.Data), want.actuator, want.actuatorSize)
			}
		}
	case getInfo, getSensor, getActuator, setActuator:
		r.event(false, "%08X asks the console for object %d, which the fake console does not answer", m.From, o.Number)
	default:
		r.event(true, "%08X sent unexpected action %d for object %d", m.From, o.Action, o.Number)
	}
}

func (r *Rack) infoAnswer(n *node, o mambanet.ObjectMessage) {
	i := int(o.Number) - 1024
	if i < 0 || i >= len(n.objects) || o.Type != mambanet.Info {
		r.event(true, "%08X sent object information of type %d for object %d", n.address, o.Type, o.Number)
		return
	}
	for _, wrong := range checkInfo(n.objects[i], o.Data) {
		r.event(true, "%08X object %d: %s", n.address, o.Number, wrong)
	}
	r.learn(n)
}

func (r *Rack) sensorAnswer(s *station, n *node, o mambanet.ObjectMessage) {
	switch {
	case o.Number == 7 && (o.Type != mambanet.Uint || len(o.Data) != 1),
		o.Number == 13 && (o.Type != mambanet.Uint || len(o.Data) != 2),
		o.Number == 15 && (o.Type != mambanet.Octets || len(o.Data) != 6):
		r.event(true, "%08X answered object %d with type %d and %d bytes", n.address, o.Number, o.Type, len(o.Data))
	case s.address != engine:
	case o.Number == 7:
		v, _ := o.Value.Number()
		n.firmware = int(v)
	case o.Number == 13:
		v, _ := o.Value.Number()
		n.count = int(v)
	case o.Number >= 1024:
		// Without hardware the engine takes over the position of the volume knobs.
		if f := n.rec.functions[o.Number]; r.checkSensor(n, o) && f.kind == volume {
			r.operate(n, o)
		}
	}
}

// sensorChanged handles an operation. It may be sent to the engine or to everybody.
func (r *Rack) sensorChanged(m mambanet.Message, o mambanet.ObjectMessage) {
	n := r.node(m.From)
	switch {
	case n == nil:
		r.event(true, "operation of object %d from unknown address %08X", o.Number, m.From)
		return
	case !n.ready:
		r.event(true, "operation of object %d by %08X before the console loaded it", o.Number, m.From)
		return
	case !r.checkSensor(n, o):
		return
	}
	if m.ID != 0 && !m.Ack {
		b, err := mambanet.ObjectMessage{Number: o.Number, Action: sensorAnswer, Value: o.Value}.MarshalBinary()
		if err == nil {
			r.route(mambanet.Message{To: m.From, From: engine, ID: m.ID, Type: mambanet.TypeObject, Ack: true, Data: b})
		}
	}
	r.operate(n, o)
}

// checkSensor reports a value the console would not accept from this object.
func (r *Rack) checkSensor(n *node, o mambanet.ObjectMessage) bool {
	i := int(o.Number) - 1024
	if i < 0 || i >= len(n.objects) || n.objects[i].sensor == mambanet.NoData {
		r.event(true, "%08X: object %d cannot be operated", n.address, o.Number)
		return false
	}
	want := n.objects[i]
	if o.Type != want.sensor || len(o.Data) != int(want.sensorSize) {
		r.event(true, "%08X object %d: type %d with %d bytes, want type %d with %d bytes", n.address, o.Number, o.Type, len(o.Data), want.sensor, want.sensorSize)
		return false
	}
	if want.sensor == mambanet.Octets {
		return true
	}
	if v := limit(o.Type, o.Data); v < want.sensorMin || v > want.sensorMax {
		r.event(true, "%08X object %d: %v is outside %v to %v", n.address, o.Number, v, want.sensorMin, want.sensorMax)
		return false
	}
	return true
}
