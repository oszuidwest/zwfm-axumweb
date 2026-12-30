// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"time"

	"github.com/oszuidwest/mambanet-go"
)

// operate changes the state of the console, like mSensorDataChanged in engine.c.
func (r *Rack) operate(n *node, o mambanet.ObjectMessage) {
	f, assigned := n.rec.functions[o.Number]
	if !assigned {
		// Never log the value: the last objects of the monitor panel are login data of a card.
		r.event(false, "%08X object %d operated, no function assigned", n.address, o.Number)
		return
	}
	now := time.Now()
	v := limit(o.Type, o.Data)
	pressed := v != 0
	// A button switches when it is pressed, and back when it was held long enough.
	toggle := pressed || now.Sub(n.changed[o.Number]) >= momentary
	n.changed[o.Number] = now
	r.event(false, "%08X object %d = %v %s", n.address, o.Number, v, buttonText(f, o.Number))

	m, mon := &r.modules[f.unit%len(r.modules)], &r.monitor
	switch f.kind {
	case level: // the echo goes to every panel, also to the sender
		m.SetFader(int(v))
	case onOff:
		m.On = m.On != toggle
	case bus:
		m.Bus[f.bus] = m.Bus[f.bus] != toggle
	case talkback:
		m.Talkback = pressed
	case alert:
		m.Alert = pressed
		r.push()
		return
	case start, stop:
		if pressed {
			m.Playing = f.kind == start
			r.push(function{kind: start, unit: f.unit}, function{kind: stop, unit: f.unit})
		}
		return
	case encoder:
		if mon.Mode >= 0 {
			if mon.Mode == modeLevel {
				m.Level = min(max(m.Level+float32(v), levelOff), m.top)
			} else {
				m.Gain = min(max(m.Gain+float32(v)/10, -20), 20)
			}
			r.modeSince = now
		}
	case encoderReset:
		if mon.Mode >= 0 && pressed {
			if mon.Mode == modeLevel {
				m.Level = 0
			} else {
				m.Gain = 0
			}
			r.modeSince = now
		}
	case controlMode:
		switch {
		case mon.Mode == f.unit && toggle:
			mon.Mode = -1
		case pressed:
			mon.Mode = f.unit
		}
		r.modeSince = now
	case preset: // recalled by timers while it is held
		r.presetSince = time.Time{}
		if pressed {
			r.presetSince = now
		}
		return
	case monitorBus:
		on := mon.Source[f.unit][f.bus] != toggle
		if pressed { // one at a time, but only when a button is pressed
			mon.Source[f.unit] = [11]bool{}
		}
		mon.Source[f.unit][f.bus] = on
		if mon.Source[f.unit] == [11]bool{} {
			mon.Source[f.unit][0] = true // the default selection
		}
	case monitorDim:
		mon.Dim[f.unit] = mon.Dim[f.unit] != toggle
	case monitorMute:
		mon.Mute[f.unit] = mon.Mute[f.unit] != toggle
	case resetPFL:
		if pressed {
			for i := range r.modules {
				r.modules[i].Bus[BusPFL] = false
			}
		}
	case volume: // sent back only when it changed
		mon.Volume[f.unit] = levelOf[int(v)] + 10
		r.push()
		return
	}
	r.push(f)
}

// timers handles what the console does by itself after an operation.
func (r *Rack) timers(now time.Time) {
	if r.monitor.Mode >= 0 && now.Sub(r.modeSince) >= 10*time.Second {
		r.monitor.Mode = -1
		r.push()
	}
	if !r.presetSince.IsZero() && now.Sub(r.presetSince) >= time.Second {
		r.presetSince = time.Time{}
		r.monitor.Preset = true
		for i := range r.modules {
			r.modules[i].Bus = [16]bool{BusProg: true}
		}
		r.event(false, "console preset 1 recalled")
		r.push()
	}
}
