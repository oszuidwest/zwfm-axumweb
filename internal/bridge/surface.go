// SPDX-License-Identifier: GPL-2.0-only

// Package bridge keeps the one connection with the console. All panels are nodes
// on that connection, and the bridge holds the last value of every object.
package bridge

// Panel is one panel as the browser sees it. N is its number in all messages.
type Panel struct {
	N          int    `json:"n"`
	Kind       string `json:"kind"` // "fader", "monitor" or "meter"
	Title      string `json:"title"`
	Configured bool   `json:"configured"`
	Top        int    `json:"top"` // level at the top of the faders in dB: 0 or 10

	Labels map[uint16]string `json:"-"` // button text per object; the browser gets these one by one
}

// Update is a value the console sent for one object. Value is a float64 or a string.
type Update struct {
	Panel  int
	Object uint16
	Value  any
}

// State is sent on every change. When Rack turns false all earlier values are stale;
// after it turns true the bridge sends every value again.
type State struct {
	Rack    bool   // the panels can be operated: all have an address, at least one is loaded and only we use them
	Problem string // empty, or one of the codes in docs/protocol.md
}

// Surface is what the web package needs. *Bridge implements it.
type Surface interface {
	Panels() []Panel
	// Subscribe calls f at once with the state and all known values, and then with every
	// change until cancel. Calls are ordered and never concurrent. The surface holds its
	// lock during a call, so f must not block or use the surface.
	Subscribe(f func(State, []Update)) (cancel func())
	// Sensor sends an operation to the console. It checks object, direction and range.
	// It fails when the console is not connected; nothing is queued for later.
	Sensor(panel int, object uint16, value float64) error
}

// Codes for State.Problem of a bridge made with New. The page has the sentences, the log has the details.
const (
	problemNoConnection = "no-connection"
	problemNoPanels     = "no-panels"
	problemNoAddress    = "no-address"
	problemLoading      = "loading"
	problemOtherProgram = "other-program"
)
