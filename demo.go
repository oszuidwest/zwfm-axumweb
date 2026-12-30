// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"

	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/lab/rack"
)

const demoPassword = "demo"

// startDemo starts a simulated console and returns how to read its panels. It
// must outlive the connection with it, so it does not stop with ctx of the program.
func startDemo() (*rack.Rack, readPanels, error) {
	console, err := rack.Start(context.Background(), rack.Options{Demo: true})
	if err != nil {
		return nil, nil, err
	}
	return console, func(context.Context, string) ([]discover.Panel, error) {
		var list []discover.Panel
		for _, p := range console.Panels() {
			list = append(list, discover.Panel(p))
		}
		return list, nil
	}, nil
}
