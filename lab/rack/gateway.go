// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

// place remembers from which client a node last announced itself.
type place struct {
	id      mambanet.Identity
	address uint32
	seen    time.Time
	client  int // index: a new client in the same place gets the messages for the old one
}

// place returns the place of an address, or nil.
func (r *Rack) place(address uint32) *place {
	for _, p := range r.places {
		if p.address == address {
			return p
		}
	}
	return nil
}

// info keeps the list of nodes, like process_reservation_information (address.c:172-247).
func (r *Rack) info(client int, a mambanet.AddressMessage, now time.Time) {
	p := r.place(a.Address)
	if p == nil {
		for _, other := range r.places {
			if other.id == a.Identity {
				p = other
				break
			}
		}
	}
	switch {
	case a.Services&valid == 0:
		if p != nil {
			r.forget(p)
		}
	case p == nil:
		r.places = append(r.places, &place{a.Identity, a.Address, now, client})
	default: // the old client is not forgotten when a node moves (address.c:231-238)
		*p = place{a.Identity, a.Address, now, client}
	}
}

// forget removes a node. The client goes too if it has no other nodes: nothing is sent to it
// until it sends something itself (address.c:39-57, if_udp.c:221-230).
func (r *Rack) forget(p *place) {
	inUse := false
	keep := r.places[:0]
	for _, other := range r.places {
		if other != p {
			keep = append(keep, other)
			inUse = inUse || other.client == p.client
		}
	}
	r.places = keep
	if !inUse && r.clients[p.client].IsValid() {
		r.event(false, "UDP client %s forgotten", r.clients[p.client])
		r.clients[p.client] = netip.AddrPort{}
	}
}

// write sends one message in one datagram to a client.
func (r *Rack) write(client int, b []byte) {
	if to := r.clients[client]; to.IsValid() && !r.cut {
		_, _ = r.socket.WriteToUDPAddrPort(b, to)
	}
}

func (r *Rack) writeAll(b []byte, except int) {
	for i := range r.clients {
		if i != except {
			r.write(i, b)
		}
	}
}

// route sends a message from the console to the client on which the address last announced
// itself, or to all clients if the address is unknown or for everyone (gateway.c:283-326).
func (r *Rack) route(m mambanet.Message) {
	b, err := m.MarshalBinary()
	if err != nil {
		r.event(true, "message to %08X: %v", m.To, err)
		return
	}
	if p := r.place(m.To); p != nil {
		r.write(p.client, b)
		return
	}
	r.writeAll(b, -1)
}

// read follows udp_receive_packets (if_udp.c:234-338).
func (r *Rack) read(socket *net.UDPConn) {
	buf := make([]byte, 65536)
	for {
		n, from, err := socket.ReadFromUDPAddrPort(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		r.mu.Lock()
		if err == nil && r.socket == socket && !r.stopped() && !r.cut {
			r.datagram(from, buf[:n])
		}
		r.mu.Unlock()
	}
}

func (r *Rack) datagram(from netip.AddrPort, b []byte) {
	if len(b) > 512 {
		r.event(true, "datagram of %d bytes from %s: the gateway reads only 512", len(b), from)
		b = b[:512]
	}
	for _, x := range b {
		message := r.collect(x)
		if message == nil {
			continue
		}
		client := slices.Index(r.clients, from)
		if client < 0 {
			if client = slices.Index(r.clients, netip.AddrPort{}); client < 0 {
				r.event(true, "no place for UDP client %s; a real gateway crashes here", from)
				return
			}
			r.clients[client] = from
			r.event(false, "new UDP client %s", from)
		}
		// The gateway looks at the first byte of the datagram, not of the message.
		r.receive(client, message, b[0] == 0x81)
	}
	if len(r.frame) > 0 {
		r.event(true, "datagram from %s ends in the middle of a message", from)
	}
}

// collect adds a byte to the frame and returns the frame when it is complete.
func (r *Rack) collect(b byte) []byte {
	if len(r.frame) == 0 && (b < 0x80 || b == 0xFF) {
		r.event(true, "byte %#02x outside a message", b)
		return nil
	}
	r.frame = append(r.frame, b)
	if b != 0xFF && len(r.frame) < 128 {
		return nil
	}
	message := r.frame
	r.frame = nil
	if b != 0xFF {
		r.event(true, "message of more than 128 bytes")
		return nil
	}
	return message
}

// receive handles a message from a client: ReceiveMessage in gateway.c, and then the programs
// behind the gateway. With echo the other clients get it too.
func (r *Rack) receive(from int, frame []byte, echo bool) {
	m, err := mambanet.ParseMessage(frame)
	if err != nil {
		r.event(true, "unreadable message: %v", err)
		return
	}
	if echo {
		r.writeAll(frame, from)
	}
	s := r.station(m.To)
	if m.To != mambanet.Broadcast && s == nil {
		if p := r.place(m.To); p != nil {
			r.write(p.client, frame)
		} else {
			r.event(true, "message from %08X to unknown address %08X", m.From, m.To)
		}
		return
	}

	switch m.Type {
	case mambanet.TypeAddress:
		a, err := mambanet.ParseAddress(m.Data)
		if err != nil {
			r.event(true, "unreadable address message: %v", err)
			return
		}
		if a.Action == addressInfo {
			r.info(from, a, time.Now())
		}
		r.addressMessage(a)
	case mambanet.TypeObject:
		o, err := mambanet.ParseObject(m.Data)
		switch {
		case err != nil:
			r.event(true, "unreadable object message from %08X: %v", m.From, err)
		case o.Action == sensorChanged:
			r.sensorChanged(m, o)
		case s == nil:
			r.event(true, "broadcast from %08X with action %d for object %d", m.From, o.Action, o.Number)
		default:
			r.toStation(s, m, o)
		}
	default:
		r.event(true, "message from %08X with unknown type %d", m.From, m.Type)
	}
}
