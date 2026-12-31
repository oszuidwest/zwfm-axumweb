// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/oszuidwest/mambanet-go"
)

// Panel is a software panel in the console's database. The fields are the same as those of
// discover.Panel, so one can be converted to the other.
type Panel struct {
	Kind       string            // "fader", "monitor" or "meter"
	Unique     uint16            // unique id, the same for hardware and software panel
	Firmware   byte              // default 2, for a meter panel 8
	Title      string            // default "Modules 1-4" and so on
	Name       string            // in the database, default "Studio fader 101" and so on
	Configured bool              // the software panel has functions assigned
	Labels     map[uint16]string // button text per object, filled in by Start
	Top        int               // level at the top of the faders in dB, filled in by Start
}

// Panels returns a normal set of panels. The first fader panel has modules 1 to 4, and so on.
func Panels(faders int, monitor, meter bool) []Panel {
	var list []Panel
	for i := range faders {
		list = append(list, Panel{Kind: "fader", Unique: uint16(101 + i), Configured: true})
	}
	if monitor {
		list = append(list, Panel{Kind: "monitor", Unique: 201, Configured: true})
	}
	if meter {
		list = append(list, Panel{Kind: "meter", Unique: 301, Configured: true})
	}
	return list
}

// products are the product numbers of the software panels.
var products = map[string]uint16{"fader": 1000, "monitor": 1002, "meter": 1003}

// object is what the console expects of one object. Types without data have size 0.
type object struct {
	name                     string
	sensor, actuator         mambanet.DataType
	sensorSize, actuatorSize byte
	sensorMin, sensorMax     float64
	actMin, actMax, actDef   float64
}

// faderObjects follows Axum4FBPFrm_2.cpp:105-173. Axum4FBPFrm_1.cpp has the same list.
func faderObjects() []object {
	var list []object
	each := func(format string, o object) {
		for strip := 1; strip <= 4; strip++ {
			o.name = fmt.Sprintf(format, strip)
			list = append(list, o)
		}
	}
	const button = mambanet.State
	each("Display %d Line 1", object{actuator: mambanet.Octets, actuatorSize: 8, actMax: 127})
	each("Display %d Line 2", object{actuator: mambanet.Octets, actuatorSize: 8, actMax: 127})
	each("Encoder %d", object{sensor: mambanet.Sint, sensorSize: 1, sensorMin: -128, sensorMax: 127})
	each("Encoder %d Switch", object{sensor: button, sensorSize: 1, sensorMax: 1})
	for n := 1; n <= 8; n++ {
		each(fmt.Sprintf("Switch %%d.%d", n), object{sensor: button, sensorSize: 1, sensorMax: 1, actuator: button, actuatorSize: 1, actMax: 1})
	}
	for n := 1; n <= 8; n++ {
		each(fmt.Sprintf("LED %%d.%d", n), object{actuator: button, actuatorSize: 1, actMax: 1})
	}
	each("Fader %d", object{sensor: mambanet.Uint, sensorSize: 2, sensorMax: 1023, actuator: mambanet.Uint, actuatorSize: 2, actMax: 1023})
	each("Fader %d touch", object{sensor: button, sensorSize: 1, sensorMax: 1})
	for n := 5; n <= 8; n++ {
		each(fmt.Sprintf("Switch %%d.%d on color", n), object{actuator: button, actuatorSize: 1, actMax: 3, actDef: 2})
	}
	for n := 5; n <= 8; n++ {
		each(fmt.Sprintf("Switch %%d.%d off color", n), object{actuator: button, actuatorSize: 1, actMax: 3})
	}
	return list
}

// monitorObjects follows AxumCRMFrm_2.cpp:105-158. In AxumCRMFrm_1.cpp only the sensors of the
// two card texts differ: an argument is missing there. This table is used for both.
func monitorObjects() []object {
	const button = mambanet.State
	var list []object
	for n := 1; n <= 54; n++ {
		list = append(list, object{name: fmt.Sprintf("Switch %d", n), sensor: button, sensorSize: 1, sensorMax: 1, actuator: button, actuatorSize: 1, actMax: 1})
	}
	list = append(list,
		object{name: "Encoder 1", sensor: mambanet.Sint, sensorSize: 1, sensorMin: -128, sensorMax: 127},
		object{name: "Encoder 1 Switch", sensor: button, sensorSize: 1, sensorMax: 1},
		object{name: "LED Bar", actuator: mambanet.Bits, actuatorSize: 1, actMin: 7, actMax: 7})
	for n := 1; n <= 4; n++ {
		list = append(list, object{name: fmt.Sprintf("Potential Meter %d", n), sensor: mambanet.Uint, sensorSize: 2, sensorMax: 1023, actuator: mambanet.Uint, actuatorSize: 2, actMax: 1023})
	}
	return append(list,
		object{name: "Jumper", sensor: button, sensorSize: 1, sensorMax: 1},
		object{name: "Chipcard switch", sensor: button, sensorSize: 1, sensorMax: 1},
		object{name: "Chipcard username", sensor: mambanet.Octets, sensorSize: 32, sensorMax: 127, actuator: mambanet.Octets, actuatorSize: 32, actMax: 127},
		object{name: "Chipcard password", sensor: mambanet.Octets, sensorSize: 16, sensorMax: 127, actuator: mambanet.Octets, actuatorSize: 16, actMax: 127})
}

// meterObjects follows AxumMeterFrm_8.cpp.
func meterObjects() []object {
	var list []object
	add := func(name string, kind mambanet.DataType, size byte, low, high, def float64) {
		list = append(list, object{name: name, actuator: kind, actuatorSize: size, actMin: low, actMax: high, actDef: def})
	}
	level := func(name string) { add(name, mambanet.Float, 2, -50, 5, -50) }
	text := func(name string) { add(name, mambanet.Octets, 8, 0, 127, 20) }
	light := func(name string) { add(name, mambanet.State, 1, 0, 1, 0) }
	for n := 1; n <= 4; n++ {
		level(fmt.Sprintf("Meter %d Left dB", n))
		level(fmt.Sprintf("Meter %d Right dB", n))
		if n > 2 {
			text(fmt.Sprintf("Meter %d Label", n))
			continue
		}
		add(fmt.Sprintf("Phase Meter %d", n), mambanet.Float, 2, 0, 2, 0)
		text(fmt.Sprintf("Meter %d Label A", n))
		text(fmt.Sprintf("Meter %d Label B", n))
	}
	text("Main/Clock Label")
	for n := 1; n <= 8; n++ {
		light(fmt.Sprintf("Redlight %d", n))
	}
	light("Second dot count down")
	light("Program end time enable")
	add("Program end hour", mambanet.Uint, 1, 0, 59, 0)
	add("Program end minute", mambanet.Uint, 1, 0, 59, 0)
	add("Program end second", mambanet.Uint, 1, 0, 59, 0)
	add("Count down seconds", mambanet.Float, 2, 0, 60, 0)
	text("Module label")
	text("Module source label")
	add("Module console", mambanet.Uint, 1, 0, 255, 0)
	level("Module Meter Left dB")
	level("Module Meter Right dB")
	text("DSP gain")
	light("LC on/off")
	add("LC frequency", mambanet.Uint, 2, 10, 20000, 80)
	light("Dyn on/off")
	text("D-Exp threshold")
	text("AGC threshold")
	text("AGC Ratio")
	both := func(name string, kind mambanet.DataType, size byte, low, high, def float64) {
		list = append(list, object{name, kind, kind, size, size, low, high, low, high, def})
	}
	both("EQ on/off", mambanet.State, 1, 0, 1, 0)
	for n := 1; n <= 6; n++ {
		both(fmt.Sprintf("EQ%d level", n), mambanet.Float, 2, -18, 18, 0)
		both(fmt.Sprintf("EQ%d frequency", n), mambanet.Uint, 2, 10, 20000, 1000)
		both(fmt.Sprintf("EQ%d Q", n), mambanet.Float, 2, 0.1, 10, 1)
		both(fmt.Sprintf("EQ%d type", n), mambanet.State, 2, 0, 7, 3)
	}
	add("Panorama", mambanet.Uint, 2, 0, 1023, 512)
	light("Show module parameters")
	light("MIC active timer")
	add("Init progress", mambanet.Uint, 1, 0, 100, 0)
	for n := 1; n <= 32; n++ {
		level(fmt.Sprintf("Small meter %d left dB", n))
		level(fmt.Sprintf("Small meter %d right dB", n))
	}
	return list
}

// objectsOf returns nil for a panel the console has no table for.
func objectsOf(product uint16, firmware byte) []object {
	switch {
	case product == products["fader"] && (firmware == 1 || firmware == 2):
		return faderObjects()
	case product == products["monitor"] && (firmware == 1 || firmware == 2):
		return monitorObjects()
	case product == products["meter"] && firmware == 8:
		return meterObjects()
	case product == 1001 && firmware == 0: // the parent of the software panels
		return []object{}
	}
	return nil
}

// services is set by mbnInit (mbn.c:174): 3 with a sensor, 0 without.
func (o object) services() byte {
	if o.sensor != mambanet.NoData {
		return 3
	}
	return 0
}

// limitSize is the number of bytes of one minimum or maximum (codec.c:575-610).
func limitSize(kind mambanet.DataType, size byte) int {
	if kind == mambanet.Octets || kind == mambanet.Bits {
		return 1
	}
	return int(size)
}

func limit(kind mambanet.DataType, b []byte) float64 {
	if kind == mambanet.Octets || kind == mambanet.Bits {
		return float64(b[0])
	}
	v, _ := mambanet.Value{Type: kind, Data: b}.Number() // no data gives 0
	return v
}

// rounded is a limit after it has been sent: a short float cannot hold every value.
func rounded(kind mambanet.DataType, size byte, v float64) float64 {
	if kind != mambanet.Float {
		return v
	}
	return limit(kind, mambanet.FloatValue(float32(v), int(size)).Data)
}

var errInfoLength = errors.New("length does not match the fields")

// parseInfo reads object information: 32 bytes name, services, sensor fields, actuator fields.
func parseInfo(b []byte) (o object, services byte, err error) {
	if len(b) < 37 {
		return o, 0, errInfoLength
	}
	name, padding, _ := bytes.Cut(b[:32], []byte{0})
	if len(bytes.Trim(padding, "\x00")) != 0 {
		return o, 0, errors.New("name is not padded with zero bytes")
	}
	o.name, services = string(name), b[32]
	o.sensor, o.sensorSize = mambanet.DataType(b[33]), b[34]
	b = b[35:]
	n := limitSize(o.sensor, o.sensorSize)
	if len(b) < 2*n+2 {
		return o, 0, errInfoLength
	}
	o.sensorMin, o.sensorMax = limit(o.sensor, b[:n]), limit(o.sensor, b[n:2*n])
	o.actuator, o.actuatorSize = mambanet.DataType(b[2*n]), b[2*n+1]
	b = b[2*n+2:]
	n = limitSize(o.actuator, o.actuatorSize)
	if len(b) != 3*n {
		return o, 0, errInfoLength
	}
	o.actMin, o.actMax, o.actDef = limit(o.actuator, b[:n]), limit(o.actuator, b[n:2*n]), limit(o.actuator, b[2*n:])
	return o, services, nil
}

// checkInfo returns one sentence for every field that differs from the table.
func checkInfo(want object, data []byte) []string {
	got, services, err := parseInfo(data)
	if err != nil {
		return []string{err.Error()}
	}
	var wrong []string
	check := func(field string, got, want any) {
		if got != want {
			wrong = append(wrong, fmt.Sprintf("%s is %v, want %v", field, got, want))
		}
	}
	check("name", got.name, want.name)
	check("services", services, want.services())
	check("sensor type", got.sensor, want.sensor)
	check("sensor size", got.sensorSize, want.sensorSize)
	check("sensor minimum", got.sensorMin, rounded(want.sensor, want.sensorSize, want.sensorMin))
	check("sensor maximum", got.sensorMax, rounded(want.sensor, want.sensorSize, want.sensorMax))
	check("actuator type", got.actuator, want.actuator)
	check("actuator size", got.actuatorSize, want.actuatorSize)
	check("actuator minimum", got.actMin, rounded(want.actuator, want.actuatorSize, want.actMin))
	check("actuator maximum", got.actMax, rounded(want.actuator, want.actuatorSize, want.actMax))
	check("actuator default", got.actDef, rounded(want.actuator, want.actuatorSize, want.actDef))
	return wrong
}

type kind int

const (
	none kind = iota
	label
	value
	encoder
	encoderReset
	level
	onOff
	bus
	talkback
	alert
	start
	stop
	signal
	peak
	processing
	controlMode
	preset
	monitorBus
	monitorDim
	monitorMute
	resetPFL
	volume
	programMeter
	monitorMeter
	moduleMeter
	meterText
	redLight
)

// function is what an object does. Numbers of modules, buses and knobs start at 0 here.
type function struct {
	kind kind
	unit int // module, monitor bus, volume knob or control mode
	bus  int
}

// functionOf is the layout, like the table node_config on the console. first is the first
// module of a fader panel. Objects without a function get nothing from the console.
func functionOf(panel string, first int, number uint16) function {
	switch panel {
	case "monitor":
		return monitorFunction(int(number))
	case "meter":
		return meterFunction(int(number))
	}
	row, module := int(number-1024)/4, first+int(number-1024)%4
	f := function{unit: module}
	switch row {
	case 0:
		f.kind = label
	case 1:
		f.kind = value
	case 2:
		f.kind = encoder
	case 3:
		f.kind = encoderReset
	case 4:
		f.kind, f.bus = bus, BusDump
	case 5:
		f.kind = talkback
	case 6:
		f.kind, f.bus = bus, BusProg
	case 8:
		f.kind, f.bus = bus, BusPFL
	case 9:
		f.kind = onOff
	case 10, 11:
		switch {
		case module == 2 || module == 3: // phones
			f.kind = alert
		case module >= 8 && module < 12 && row == 10: // players
			f.kind = start
		case module >= 8 && module < 12:
			f.kind = stop
		}
	case 12:
		f.kind = peak
	case 13:
		f.kind = signal
	case 14, 15:
		f.kind = processing
	case 16, 17, 18, 19:
		f.kind, f.bus = bus, BusAux1+row-16
	case 20:
		f.kind = level
	}
	if f.kind == none {
		return function{}
	}
	return f
}

func monitorFunction(number int) function {
	switch {
	case number < 1040:
		return function{kind: controlMode, unit: number - 1024}
	case number == 1040:
		return function{kind: preset}
	case number >= 1046 && number <= 1053:
		return function{kind: monitorBus, bus: number - 1046}
	case number >= 1055 && number <= 1057:
		return function{kind: monitorBus, bus: number - 1047}
	case number == 1058:
		return function{kind: monitorDim}
	case number == 1059:
		return function{kind: monitorMute}
	case number >= 1060 && number <= 1067:
		return function{kind: monitorBus, unit: 1, bus: number - 1060}
	case number >= 1069 && number <= 1071:
		return function{kind: monitorBus, unit: 1, bus: number - 1061}
	case number == 1072:
		return function{kind: monitorDim, unit: 1}
	case number == 1073:
		return function{kind: monitorMute, unit: 1}
	case number == 1074:
		return function{kind: resetPFL}
	case number >= 1081 && number <= 1084:
		return function{kind: volume, unit: number - 1081}
	}
	return function{}
}

func meterFunction(number int) function {
	switch {
	case number == 1024 || number == 1025:
		return function{kind: programMeter}
	case number == 1027:
		return function{kind: meterText}
	case number == 1029 || number == 1030:
		return function{kind: monitorMeter}
	case number == 1032:
		return function{kind: meterText, unit: 1}
	case number == 1041:
		return function{kind: redLight}
	case number >= 1096 && number < 1160:
		return function{kind: moduleMeter, unit: (number - 1096) / 2}
	}
	return function{}
}

var busNames = [16]string{"PGM", "SUB", "AUX 1", "AUX 2", "AUX 3", "AUX 4", "DUMP", "PFL"}

// buttonText is the text the console stores with a function.
func buttonText(f function, number uint16) string {
	switch f.kind {
	case encoderReset:
		return "RESET"
	case bus:
		return busNames[f.bus]
	case onOff:
		return "ON"
	case talkback:
		return "TALK"
	case alert:
		return "ALERT"
	case start:
		return "START"
	case stop:
		return "STOP"
	case signal:
		return "SIGNAL"
	case peak:
		return "PEAK"
	case processing:
		if number < 1084 {
			return "EQ"
		}
		return "DYN"
	case controlMode:
		return strings.TrimSpace(modeLabels[f.unit])
	case preset:
		return "PRESET 1"
	case monitorBus:
		if f.bus < 8 {
			return busNames[f.bus]
		}
		return fmt.Sprintf("EXT %d", f.bus-7)
	case monitorDim:
		return "DIM"
	case monitorMute:
		return "MUTE"
	case resetPFL:
		return "PFL RESET"
	}
	return ""
}

// fixedColor returns the button colors that differ from the firmware default: a yellow PFL
// button and a green start button. The console sends these once, before the functions.
func fixedColor(panel string, number uint16) (color uint32, ok bool) {
	switch {
	case panel != "fader":
		return 0, false
	case number >= 1112 && number < 1116:
		return 3, true
	case number >= 1120 && number < 1124:
		return 1, true
	}
	return 0, false
}
