// SPDX-License-Identifier: GPL-2.0-only

package rack

import (
	"fmt"
	"strings"

	"github.com/oszuidwest/mambanet-go"
	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

// Panels returns a normal set of panels. The first fader panel has modules 1 to 4, and so on.
func Panels(faders int, monitor, meter bool) []discover.Panel {
	var list []discover.Panel
	for i := range faders {
		list = append(list, discover.Panel{Kind: "fader", Unique: uint16(101 + i), Configured: true})
	}
	if monitor {
		list = append(list, discover.Panel{Kind: "monitor", Unique: 201, Configured: true})
	}
	if meter {
		list = append(list, discover.Panel{Kind: "meter", Unique: 301, Configured: true})
	}
	return list
}

// objectsOf returns nil for a panel the console has no table for.
func objectsOf(product uint16, firmware byte) []mambanet.Object {
	if product == 1001 && firmware == 0 { // the parent of the software panels
		return []mambanet.Object{}
	}
	for _, name := range []string{"fader", "monitor", "meter"} {
		if kind, ok := panel.Lookup(name, firmware); ok && kind.Product == product {
			return kind.Objects
		}
	}
	return nil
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
