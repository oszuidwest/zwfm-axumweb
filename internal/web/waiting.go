// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"errors"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
)

// Waiting is a surface without panels, for as long as the console is not found. Its
// value is the code of the protocol that says why.
type Waiting string

// Panels implements bridge.Surface.
func (Waiting) Panels() []bridge.Panel { return nil }

// Subscribe implements bridge.Surface.
func (w Waiting) Subscribe(f func(bridge.State, []bridge.Update)) (cancel func()) {
	f(bridge.State{Problem: string(w)}, nil)
	return func() {}
}

// Sensor implements bridge.Surface.
func (Waiting) Sensor(int, uint16, float64) error { return errors.New("console is not found yet") }
