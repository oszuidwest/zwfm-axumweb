// SPDX-License-Identifier: GPL-2.0-only

// Axumweb shows and operates a D&R Axum radio console in the browser.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"syscall"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/internal/web"
)

const (
	defaultListen = "127.0.0.1:8094"
	gatewayPort   = "34848"
	localPort     = 34849 // always the same, see bridge.Config
	retryMax      = 30 * time.Second
	refreshEvery  = time.Minute
	// Windows ends the program 5 seconds after its window is closed.
	closeTimeout = 4 * time.Second
)

type config struct {
	Console  string `json:"console"`
	Listen   string `json:"listen"`
	Password string `json:"password"` // to operate; empty means view-only

	localPort    int           // 0 with -demo and in tests: any port
	refreshEvery time.Duration // between two looks at the panels of a connected console
}

func loadConfig(path string) (config, error) {
	cfg := config{Listen: defaultListen, localPort: localPort, refreshEvery: refreshEvery}
	data, err := os.ReadFile(path) //nolint:gosec // the user names this file
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, fmt.Errorf("%s does not exist: copy config.example.json, or start with -demo", path)
	}
	if err != nil {
		return cfg, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields() // a typo in "password" must not go unnoticed
	if err := d.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Console == "" {
		return cfg, fmt.Errorf("%s: the address of the console is missing", path)
	}
	return cfg, nil
}

// readPanels asks a console which panels it has.
type readPanels func(ctx context.Context, host string) ([]discover.Panel, error)

// merge returns what the console lists now, plus the known panels that are missing
// from it: a console that restarts lists nothing for a while. changed tells whether
// anything is new or different.
func merge(known, list []discover.Panel) (all []discover.Panel, changed bool) {
	find := func(in []discover.Panel, p discover.Panel) int {
		return slices.IndexFunc(in, func(o discover.Panel) bool { return o.Kind == p.Kind && o.Unique == p.Unique })
	}
	all = slices.Clone(list)
	for _, p := range list {
		i := find(known, p)
		changed = changed || i < 0 || !reflect.DeepEqual(known[i], p)
	}
	for _, p := range known {
		if find(list, p) < 0 {
			all = append(all, p)
		}
	}
	return all, changed
}

// open prepares the connection. Nothing is sent yet.
func open(cfg config, panels []discover.Panel, log *slog.Logger) (*bridge.Bridge, web.Labels, error) {
	address := cfg.Console
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, gatewayPort)
	}
	labels := web.Labels{}
	settings := bridge.Config{Address: address, LocalPort: cfg.localPort}
	for i, p := range panels {
		labels[i+1] = p.Labels // the bridge numbers the panels in this order
		settings.Panels = append(settings.Panels, bridge.PanelConfig{
			Kind: p.Kind, Unique: p.Unique, Firmware: p.Firmware, Name: p.Name, Title: p.Title, Configured: p.Configured, Top: p.Top,
		})
	}
	console, err := bridge.New(settings, log)
	return console, labels, err
}

// start connects with the console. stop waits until the connection is closed.
func start(console *bridge.Bridge) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		console.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// follow reads the panels again and again until ctx ends, and connects anew when
// they changed. Not without a change: every new connection makes the console write
// to its database. It returns how to close the last connection, or nil.
func follow(ctx context.Context, cfg config, read readPanels, waiting *web.Waiting, server *web.Server, log *slog.Logger) (stop func()) {
	host := cfg.Console
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	var known []discover.Panel
	var console *bridge.Bridge
	logged := ""
	for wait := time.Second; ; {
		list, err := read(ctx, host)
		if ctx.Err() != nil {
			return stop
		}
		problem := "not-found"
		all, changed := merge(known, list)
		if err == nil && stop == nil && !slices.ContainsFunc(all, func(p discover.Panel) bool { return p.Configured }) {
			problem, err = "no-panels", errors.New("no software panel has functions assigned")
		} else if err == nil && changed && (console == nil || !console.Pending()) {
			var next *bridge.Bridge
			var labels web.Labels
			if next, labels, err = open(cfg, all, log); err == nil {
				// Nobody can operate next before it is connected, so also not halfway.
				server.Use(next, labels)
				if stop != nil {
					log.Info("the panels on the console changed, connecting again")
					stop() // first, because the local UDP port is always the same
					if ctx.Err() != nil {
						return nil
					}
				}
				known, console, stop = all, next, start(next)
			}
		}
		if err == nil {
			logged = ""
		} else {
			if stop == nil {
				waiting.Report(problem)
			}
			if reason := err.Error(); logged == "" || stop == nil && reason != logged {
				logged = reason
				log.Warn("no panels from the console, will keep trying", "console", cfg.Console, "error", err)
			}
		}
		pause := cfg.refreshEvery
		if stop == nil {
			pause = wait
			wait = min(2*wait, retryMax)
		}
		select {
		case <-ctx.Done():
			return stop
		case <-time.After(pause):
		}
	}
}

// serve runs until ctx ends. The page is up at once, also without a console.
func serve(ctx context.Context, cfg config, read readPanels, listener net.Listener, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	waiting := web.NewWaiting()
	server := web.New(waiting, cfg.Password, nil, log)
	httpServer := &http.Server{Handler: server, ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
		cancel()
	}()
	log.Info("page ready", "address", "http://"+listener.Addr().String())

	stop := follow(ctx, cfg, read, waiting, server, log)
	log.Info("stopping")
	_ = httpServer.Close()
	server.Close() // releases pressed buttons, so before disconnecting
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		if stop != nil {
			stop()
		}
	}()
	select {
	case <-closed:
	case <-time.After(closeTimeout):
		log.Warn("the connection with the console did not close in time")
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func run(ctx context.Context, path string, demo bool, log *slog.Logger) error {
	var cfg config
	read := readPanels(discover.Read)
	if demo {
		console, demoPanels, err := startDemo()
		if err != nil {
			return err
		}
		defer console.Close()
		cfg = config{Console: console.Addr(), Listen: defaultListen, Password: demoPassword, refreshEvery: refreshEvery}
		read = demoPanels
	} else {
		var err error
		if cfg, err = loadConfig(path); err != nil {
			return err
		}
	}
	if cfg.Password == "" {
		log.Warn("no password in the settings: view-only")
	}
	// Before contacting the console: a second copy of this program must stop here.
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, read, listener, log)
}

func main() {
	path := flag.String("config", "config.json", "settings `file`")
	demo := flag.Bool("demo", false, "use a simulated console, without settings; the password is \""+demoPassword+"\"")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// Closing the console window on Windows arrives as SIGTERM. A second Ctrl+C
	// does nothing, because held buttons must be released first.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *path, *demo, log)
	stop()
	if err != nil {
		log.Error("stopped", "error", err)
		os.Exit(1)
	}
}
