// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"fmt"
	"slices"

	"github.com/oszuidwest/mambanet-go"
)

// Bus numbers in Module.Bus.
const (
	BusProg = 0
	BusSub  = 1
	BusAux1 = 2
	BusDump = 6
	BusPFL  = 7
)

const (
	levelOff = -140 // dB, fader closed
	meterOff = -50  // dB
)

// Module is the state of one channel. Level is in dB; use Fader and SetFader for positions.
type Module struct {
	top      float32 // dB at the top of the fader, a setting of the whole console
	Name     string  // source name, at most 8 characters
	Level    float32
	On       bool
	Bus      [16]bool
	Talkback bool
	Alert    bool
	Playing  bool
	Gain     float32 // dB, changed with the encoder while a control mode is chosen
	Meter    float32 // dB, -50 to 5
	Signal   bool
	Peak     bool
}

// Fader is the position the console sends to the panels, 0 to 1023.
func (m Module) Fader() int { return position(m.Level, 10-float64(m.top)) }

// SetFader sets the level that belongs to a position from 0 to 1023.
func (m *Module) SetFader(pos int) { m.Level = levelOf[min(max(pos, 0), 1023)] - (10 - m.top) }

// Monitor is the state of the monitor panel: two monitor buses and four volume knobs.
type Monitor struct {
	Source [2][11]bool
	Dim    [2]bool
	Mute   [2]bool
	Volume [4]float32 // dB
	Preset bool       // console preset 1 has been recalled
	Mode   int        // chosen control mode, 0 to 15, or -1
}

// Knob is the position of volume knob n (1 to 4), 0 to 1023.
func (m Monitor) Knob(n int) int { return position(m.Volume[n-1], -10) }

// positionOf and levelOf translate between tenths of dB and fader positions. The console reads
// a table from its database. These are its values at every 5 dB, with a straight line between
// them. That is at most one position off, which can move an echo by a few positions.
var positionOf, levelOf = func() (pos [1500]int, lev [1024]float32) {
	points := []int{0, 2, 5, 7, 10, 12, 15, 17, 20, 23, 25, 28, 30, 33, 35, 38, 41, 74, 107, 130, 153, 219, 285, 346, 408, 472, 536, 648, 815, 913, 1021}
	for i := range pos {
		from, to, width := points[i/50], points[i/50+1], 50.0
		if i >= 1450 {
			width = 49 // the table ends at 9.9 dB
		}
		pos[i] = from + int(float64(to-from)*float64(i%50)/width+0.5)
	}
	// Not every position is in the table. The others get the level of the position below them
	// (db.c:1876-1888), so the console often sends back a slightly lower position.
	last, i := float32(levelOff), 0
	for p := range lev {
		for i < len(pos) && pos[i] <= p {
			last = float32(i-1400) / 10
			i++
		}
		lev[p] = last
	}
	return pos, lev
}()

// position rounds down, like the C code does (engine.c:9327). C may calculate this with 32 bits
// or with more, depending on the compiler. With 32 bits an echo is at most 3 positions lower
// than what was sent, with more at most 6. This is the second one.
func position(db float32, reserve float64) int {
	i := int((float64(db)+reserve)*10 + 1400)
	return positionOf[min(max(i, 0), 1499)]
}

// startModules is the state after a restart: faders closed, modules off, only Prog on.
func startModules(top int) [32]Module {
	names := []string{
		"Mic 1", "Mic 2", "Phone 1", "Phone 2", "Guest 1", "Guest 2", "Guest 3", "Remote",
		"Player 1", "Player 2", "Player 3", "Player 4", "Laptop", "Aux in", "Studio 2", "News",
	}
	var modules [32]Module
	for i := range modules {
		m := &modules[i]
		m.Name, m.Level, m.Meter = fmt.Sprintf("Line %d", i+1), levelOff, meterOff
		if i < len(names) {
			m.Name = names[i]
		}
		m.top = float32(top)
		m.Bus[BusProg] = true
	}
	return modules
}

func startMonitor() Monitor {
	m := Monitor{Volume: [4]float32{-10, -10, -10, -10}, Mode: -1}
	m.Source[0][0], m.Source[1][0] = true, true
	return m
}

var modeLabels = [16]string{
	" Source ", "D-Exp Th", "EQ1 lvl ", "EQ1 freq", "Src gain", " AGC Th ", "EQ2 lvl ", "EQ2 freq",
	"  Gain  ", "  AGC   ", "EQ3 lvl ", "EQ3 freq", "Low cut ", " Preset ", "  Pan   ", " Level  ",
}

// modeLevel is the control mode for the module level. The fake console treats all others as gain.
const modeLevel = 15

func state(on bool) *mambanet.Value {
	v := mambanet.StateValue(0, 1)
	if on {
		v.Data[0] = 1
	}
	return &v
}

// text is always 8 bytes. The console fills up names with zero bytes, not with spaces.
func text(s string) *mambanet.Value {
	b := make([]byte, 8)
	copy(b, s)
	return &mambanet.Value{Type: mambanet.Octets, Data: b}
}

// valueOf is the current value of a function, or nil if the console never sends one.
func (r *Rack) valueOf(f function) *mambanet.Value {
	m, mon := &r.modules[f.unit%len(r.modules)], &r.monitor
	switch f.kind {
	case label:
		switch {
		case mon.Mode >= 0:
			return text(modeLabels[mon.Mode])
		case f.unit < 9:
			return text(fmt.Sprintf(" Mod %d  ", f.unit+1))
		}
		return text(fmt.Sprintf(" Mod %d ", f.unit+1))
	case value:
		switch {
		case mon.Mode == modeLevel: // like C, this shows -0 at the top of the fader
			return text(fmt.Sprintf(" %4.0f dB", m.Level))
		case mon.Mode >= 0:
			return text(fmt.Sprintf(" %+5.1f", m.Gain))
		}
		return text(m.Name)
	case level:
		v := mambanet.UintValue(uint32(m.Fader()), 2)
		return &v
	case onOff:
		return state(m.On)
	case bus:
		return state(m.Bus[f.bus])
	case talkback:
		return state(m.Talkback)
	case alert:
		return state(m.Alert)
	case start:
		return state(m.Playing)
	case stop:
		return state(!m.Playing)
	case signal:
		return state(m.Signal)
	case peak:
		return state(m.Peak)
	case processing:
		return state(false)
	case controlMode:
		return state(mon.Mode == f.unit)
	case preset:
		return state(mon.Preset)
	case monitorBus:
		return state(mon.Source[f.unit][f.bus])
	case monitorDim:
		return state(mon.Dim[f.unit])
	case monitorMute:
		return state(mon.Mute[f.unit])
	case resetPFL: // lit while any module is on PFL (engine.c:10255)
		return state(r.anyPFL())
	case volume:
		v := mambanet.UintValue(uint32(mon.Knob(f.unit+1)), 2)
		return &v
	case programMeter:
		return meterValue(r.programLevel())
	case monitorMeter:
		if mon.Mute[0] {
			return meterValue(meterOff)
		}
		return meterValue(r.programLevel())
	case moduleMeter:
		return meterValue(m.Meter)
	case meterText:
		return text([]string{"Program", "Monitor"}[f.unit])
	case redLight:
		return state(r.microphoneOpen())
	}
	return nil
}

func meterValue(db float32) *mambanet.Value {
	v := mambanet.FloatValue(min(max(db, meterOff), 5), 2)
	return &v
}

// programLevel is the loudest module on the program bus.
func (r *Rack) programLevel() float32 {
	top := float32(meterOff)
	for i := range r.modules {
		if m := &r.modules[i]; m.On && m.Bus[BusProg] {
			top = max(top, m.Meter)
		}
	}
	return top
}

// microphoneOpen is what lights a red light: a source that has it assigned is in a module that
// is on, with the fader open and on a bus (engine.c:14839-14973). Here those are Mic 1 and Mic 2.
func (r *Rack) microphoneOpen() bool {
	return slices.ContainsFunc(r.modules[:2], func(m Module) bool {
		return m.On && m.Level > -80 && slices.Contains(m.Bus[:], true)
	})
}

func (r *Rack) anyPFL() bool {
	for i := range r.modules {
		if r.modules[i].Bus[BusPFL] {
			return true
		}
	}
	return false
}
