// SPDX-License-Identifier: GPL-2.0-only

// Command axum-lab runs a fake D&R Axum console, to try the program without a real one.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/lab/rack"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:34848", "UDP address to listen on")
	faders := flag.Int("faders", 4, "number of fader panels, 0 to 8")
	monitor := flag.Bool("monitor", true, "add a monitor panel")
	meter := flag.Bool("meter", true, "add a meter panel")
	firmware := flag.Int("firmware", 2, "firmware of the fader panels and the monitor panel, 1 or 2")
	bare := flag.Bool("bare", false, "add a fader panel that was never set up on the console")
	demo := flag.Bool("demo", false, "let levels, faders and buttons change by themselves")
	top := flag.Int("top", 0, "level at the top of the faders in dB, 0 or 10")
	noHardware := flag.Bool("no-hardware", false, "act as if the hardware panels are switched off")
	flag.Parse()

	panels := rack.Panels(*faders, *monitor, *meter)
	if *bare {
		panels = append(panels, discover.Panel{Kind: "fader", Unique: 150})
	}
	for i := range panels {
		if panels[i].Kind != "meter" {
			panels[i].Firmware = byte(*firmware)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	r, err := rack.Start(ctx, rack.Options{
		Addr: *addr, Panels: panels, Demo: *demo, Top: *top, NoHardware: *noHardware,
		Log: func(e rack.Event) {
			mark := " "
			if e.Error {
				mark = "!"
			}
			fmt.Printf("%s %s %s\n", e.Time.Format("15:04:05.000"), mark, e.Text)
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "axum-lab:", err)
		os.Exit(1)
	}
	fmt.Printf("Fake Axum console on %s, UDP. Stop with Ctrl-C. Lines with ! are errors.\n", r.Addr())
	for _, p := range r.Panels() {
		note := ""
		if !p.Configured {
			note = ", not set up"
		}
		fmt.Printf("  %-8s id %d, firmware %d: %s%s\n", p.Kind, p.Unique, p.Firmware, p.Title, note)
	}
	<-ctx.Done()
	stop()
	r.Close()
	fmt.Printf("Stopped, %d errors.\n", len(r.Errors()))
}
