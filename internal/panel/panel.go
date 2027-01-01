// SPDX-License-Identifier: GPL-2.0-only

// Package panel holds the object tables of the software panels. The console stores
// its assignments per product, firmware version and object number, and it rewrites
// what it stored when a panel has another number of objects. So these tables must
// equal the ones of the original Windows program.
package panel

import (
	"fmt"

	"github.com/oszuidwest/mambanet-go"
)

// Kind is one kind of panel.
type Kind struct {
	Product     uint16
	Description string
	Objects     []mambanet.Object // numbered from mambanet.FirstObject
}

// Hidden reports whether an object never goes to a browser and cannot be operated.
// The card reader of the monitor panel holds a name and a password, which are not
// logged either. On the meter panel these are the settings and the small meters of the
// modules, which are not on the page.
func Hidden(kind string, object uint16) bool {
	switch kind {
	case "monitor":
		return object >= 1086 && object <= 1088
	case "meter":
		return object >= 1055 && object != 1094 // 1094 is the microphone timer
	}
	return false
}

// tables holds the objects for Button. Every firmware version of a kind has the same ones.
var tables = map[string]Kind{"fader": fader(), "monitor": monitor(), "meter": meter()}

// Button reports whether value 1 of an object means pressed. For a fader or encoder it
// is just a position or a step.
func Button(kind string, object uint16) bool {
	i, objects := int(object)-mambanet.FirstObject, tables[kind].Objects
	return i >= 0 && i < len(objects) && objects[i].Sensor.Type == mambanet.State
}

var (
	button   = mambanet.Range{Type: mambanet.State, Size: 1, Max: 1}
	light    = mambanet.Range{Type: mambanet.State, Size: 1, Max: 1}
	encoder  = mambanet.Range{Type: mambanet.Sint, Size: 1, Min: -128, Max: 127}
	position = mambanet.Range{Type: mambanet.Uint, Size: 2, Max: 1023}
	onColor  = mambanet.Range{Type: mambanet.State, Size: 1, Max: 3, Default: 2}
	offColor = mambanet.Range{Type: mambanet.State, Size: 1, Max: 3}
)

func octets(size int) mambanet.Range {
	return mambanet.Range{Type: mambanet.Octets, Size: size, Max: 127}
}

// Lookup returns the table for a kind and firmware major version, or false when
// there is none. Versions 1 and 2 have the same objects.
func Lookup(kind string, firmware byte) (Kind, bool) {
	switch {
	case kind == "fader" && (firmware == 1 || firmware == 2):
		return fader(), true
	case kind == "monitor" && (firmware == 1 || firmware == 2):
		return monitor(), true
	case kind == "meter" && firmware == 8:
		return meter(), true
	}
	return Kind{}, false
}

// fader is the panel with four faders (4FBP): 120 objects.
func fader() Kind {
	k := Kind{Product: 1000, Description: "Axum-4FBP Software node"}
	// strips adds the same object for each of the four strips.
	strips := func(format string, frequency byte, sensor, actuator mambanet.Range) {
		for strip := 1; strip <= 4; strip++ {
			k.Objects = append(k.Objects, mambanet.Object{
				Description: fmt.Sprintf(format, strip), Frequency: frequency, Sensor: sensor, Actuator: actuator,
			})
		}
	}
	none := mambanet.Range{}
	strips("Display %d Line 1", 0, none, octets(8))
	strips("Display %d Line 2", 0, none, octets(8))
	strips("Encoder %d", 1, encoder, none)
	strips("Encoder %d Switch", 1, button, none)
	for row := 1; row <= 8; row++ {
		strips(fmt.Sprintf("Switch %%d.%d", row), 1, button, light)
	}
	for row := 1; row <= 8; row++ {
		strips(fmt.Sprintf("LED %%d.%d", row), 0, none, light)
	}
	strips("Fader %d", 1, position, position)
	strips("Fader %d touch", 1, button, none)
	for row := 5; row <= 8; row++ {
		strips(fmt.Sprintf("Switch %%d.%d on color", row), 0, none, onColor)
	}
	for row := 5; row <= 8; row++ {
		strips(fmt.Sprintf("Switch %%d.%d off color", row), 0, none, offColor)
	}
	return k
}

// monitor is the monitor panel (CRM): 65 objects.
func monitor() Kind {
	k := Kind{Product: 1002, Description: "Axum-CRM Software node"}
	add := func(description string, frequency byte, sensor, actuator mambanet.Range) {
		k.Objects = append(k.Objects, mambanet.Object{
			Description: description, Frequency: frequency, Sensor: sensor, Actuator: actuator,
		})
	}
	none := mambanet.Range{}
	for i := 1; i <= 54; i++ {
		add(fmt.Sprintf("Switch %d", i), 1, button, light)
	}
	add("Encoder 1", 1, encoder, none)
	add("Encoder 1 Switch", 1, button, none)
	add("LED Bar", 0, none, mambanet.Range{Type: mambanet.Bits, Size: 1, Min: 7, Max: 7})
	for i := 1; i <= 4; i++ {
		add(fmt.Sprintf("Potential Meter %d", i), 3, position, position)
	}
	add("Jumper", 1, button, none)
	add("Chipcard switch", 1, button, none)
	add("Chipcard username", 0, octets(32), octets(32))
	add("Chipcard password", 0, octets(16), octets(16))
	return k
}

// meter is the meter panel: 136 objects.
func meter() Kind {
	k := Kind{Product: 1003, Description: "Axum-Meter Software node"}
	text := mambanet.Range{Type: mambanet.Octets, Size: 8, Max: 127, Default: 20}
	level := mambanet.Range{Type: mambanet.Float, Size: 2, Min: -50, Max: 5, Default: -50}
	frequency := mambanet.Range{Type: mambanet.Uint, Size: 2, Min: 10, Max: 20000, Default: 80}
	number := func(top float64) mambanet.Range { return mambanet.Range{Type: mambanet.Uint, Size: 1, Max: top} }
	show := func(actuator mambanet.Range, descriptions ...string) {
		for _, d := range descriptions {
			k.Objects = append(k.Objects, mambanet.Object{Description: d, Actuator: actuator})
		}
	}
	both := func(r mambanet.Range, description string) {
		k.Objects = append(k.Objects, mambanet.Object{Description: description, Frequency: 1, Sensor: r, Actuator: r})
	}
	for i := 1; i <= 4; i++ {
		show(level, fmt.Sprintf("Meter %d Left dB", i), fmt.Sprintf("Meter %d Right dB", i))
		if i <= 2 {
			show(mambanet.Range{Type: mambanet.Float, Size: 2, Max: 2}, fmt.Sprintf("Phase Meter %d", i))
			show(text, fmt.Sprintf("Meter %d Label A", i), fmt.Sprintf("Meter %d Label B", i))
		} else {
			show(text, fmt.Sprintf("Meter %d Label", i))
		}
	}
	show(text, "Main/Clock Label")
	for i := 1; i <= 8; i++ {
		show(light, fmt.Sprintf("Redlight %d", i))
	}
	show(light, "Second dot count down", "Program end time enable")
	show(number(59), "Program end hour", "Program end minute", "Program end second")
	show(mambanet.Range{Type: mambanet.Float, Size: 2, Max: 60}, "Count down seconds")
	show(text, "Module label", "Module source label")
	show(number(255), "Module console")
	show(level, "Module Meter Left dB", "Module Meter Right dB")
	show(text, "DSP gain")
	show(light, "LC on/off")
	show(frequency, "LC frequency")
	show(light, "Dyn on/off")
	show(text, "D-Exp threshold", "AGC threshold", "AGC Ratio")
	both(light, "EQ on/off")
	frequency.Default = 1000
	for i := 1; i <= 6; i++ {
		both(mambanet.Range{Type: mambanet.Float, Size: 2, Min: -18, Max: 18}, fmt.Sprintf("EQ%d level", i))
		both(frequency, fmt.Sprintf("EQ%d frequency", i))
		both(mambanet.Range{Type: mambanet.Float, Size: 2, Min: 0.1, Max: 10, Default: 1}, fmt.Sprintf("EQ%d Q", i))
		both(mambanet.Range{Type: mambanet.State, Size: 2, Max: 7, Default: 3}, fmt.Sprintf("EQ%d type", i))
	}
	show(mambanet.Range{Type: mambanet.Uint, Size: 2, Max: 1023, Default: 512}, "Panorama")
	show(light, "Show module parameters", "MIC active timer")
	show(number(100), "Init progress")
	for i := 1; i <= 32; i++ {
		show(level, fmt.Sprintf("Small meter %d left dB", i), fmt.Sprintf("Small meter %d right dB", i))
	}
	return k
}
