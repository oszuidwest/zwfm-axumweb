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

// Private reports whether an object carries card login data. Such an object must
// never be shown, logged or operated.
func (k Kind) Private(object uint16) bool {
	return k.Product == 1002 && object >= 1086 && object <= 1088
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
	if firmware != 1 && firmware != 2 {
		return Kind{}, false
	}
	switch kind {
	case "fader":
		return fader(), true
	case "monitor":
		return monitor(), true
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
