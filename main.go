// SPDX-License-Identifier: GPL-2.0-only

// Axumweb shows and operates a D&R Axum radio console in the browser.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/internal/web"
)

const (
	defaultListen = "127.0.0.1:8094"
	defaultData   = "axumweb.json"
	gatewayPort   = "34848"
	localPort     = 34849 // always the same, see bridge.Config
	retryMax      = 30 * time.Second
	refreshEvery  = time.Minute
	addressEvery  = time.Second
	// Windows ends the program 5 seconds after its window is closed.
	closeTimeout = 4 * time.Second
)

type config struct {
	listen string
	data   string // file with the users and settings
	login  access.Config
	admin  string

	localPort    int           // 0 with -demo and in tests: any port
	refreshEvery time.Duration // between two looks at the panels of a connected console
}

var (
	idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

	// The address of the page, as a browser sends it. Microsoft only allows http for localhost.
	addressPattern = regexp.MustCompile(`(?i)^(https://[a-z0-9.-]+|http://localhost)(:[1-9][0-9]{0,4})?/?$`)
)

// loadConfig reads the environment. What a manager can change is on the page instead.
func loadConfig(env func(string) string) (config, error) {
	cfg := config{
		listen: cmp.Or(env("AXUMWEB_LISTEN"), defaultListen), data: cmp.Or(env("AXUMWEB_DATA"), defaultData),
		localPort: localPort, refreshEvery: refreshEvery,
	}
	var missing []string
	need := func(name string) string {
		value := env(name)
		if value == "" {
			missing = append(missing, name)
		}
		return value
	}
	address := need("AXUMWEB_URL")
	id := func(name string) string { return strings.ToLower(need(name)) } // as Microsoft writes them
	cfg.login = access.Config{Tenant: id("AXUMWEB_TENANT_ID"), ClientID: id("AXUMWEB_CLIENT_ID"), ClientSecret: need("AXUMWEB_CLIENT_SECRET")}
	cfg.admin = id("AXUMWEB_ADMIN")
	if len(missing) > 0 {
		return cfg, fmt.Errorf("set %s, or start with -demo", strings.Join(missing, ", "))
	}
	// The tenant "common" would let every Microsoft account in, and an account name can go to somebody else.
	if !idPattern.MatchString(cfg.login.Tenant) || !idPattern.MatchString(cfg.admin) {
		return cfg, errors.New("AXUMWEB_TENANT_ID and AXUMWEB_ADMIN must be IDs like 00000000-0000-0000-0000-000000000000")
	}
	u, err := url.Parse(strings.TrimSuffix(address, "/"))
	if err != nil || !addressPattern.MatchString(address) {
		return cfg, fmt.Errorf("AXUMWEB_URL %q must be like https://axum.example.org, or http://localhost; write a name with letters like ü in its xn-- form", address)
	}
	port := map[string]string{"http": ":80", "https": ":443"}[u.Scheme] // a browser leaves it out
	cfg.login.URL = &url.URL{Scheme: u.Scheme, Host: strings.TrimSuffix(u.Host, port)}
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
func open(cfg config, address string, panels []discover.Panel, log *slog.Logger) (*bridge.Bridge, web.Labels, error) {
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
func follow(ctx context.Context, cfg config, address string, read readPanels, waiting *web.Waiting, server *web.Server, log *slog.Logger) (stop func()) {
	host := address
	if h, _, err := net.SplitHostPort(address); err == nil {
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
			if next, labels, err = open(cfg, address, all, log); err == nil {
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
				log.Warn("no panels from the console, will keep trying", "console", address, "error", err)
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

// followAddress does the same for the address that a manager sets on the page, also
// when it changes.
func followAddress(ctx context.Context, cfg config, read readPanels, waiting *web.Waiting, server *web.Server, store *access.Store, log *slog.Logger) (stop func()) {
	for {
		address := store.Settings().Console
		same, moved := context.WithCancel(ctx)
		go func() {
			defer moved()
			for same.Err() == nil && store.Settings().Console == address {
				select {
				case <-same.Done():
				case <-time.After(addressEvery):
				}
			}
		}()
		stop = nil
		if address == "" {
			waiting.Report("no-address-set")
			<-same.Done()
		} else {
			waiting.Report("searching")
			stop = follow(same, cfg, address, read, waiting, server, log)
		}
		if ctx.Err() != nil {
			return stop
		}
		log.Info("another address for the console", "console", store.Settings().Console)
		server.Use(waiting, nil) // releases pressed buttons, so before disconnecting
		if stop != nil {
			stop()
		}
	}
}

// serve runs until ctx ends. The page is up at once, also without a console.
func serve(ctx context.Context, cfg config, gate *access.Gate, read readPanels, listener net.Listener, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	waiting := web.NewWaiting()
	server := web.New(waiting, gate, nil, log)
	httpServer := &http.Server{Handler: server, ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
		cancel()
	}()
	log.Info("page ready", "listen", listener.Addr().String(), "address", gate.Address())

	stop := followAddress(ctx, cfg, read, waiting, server, gate.Store(), log)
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

func run(ctx context.Context, demo bool, log *slog.Logger) error {
	var gate *access.Gate
	cfg := config{listen: cmp.Or(os.Getenv("AXUMWEB_LISTEN"), defaultListen), refreshEvery: refreshEvery}
	read := readPanels(discover.Read)
	if demo {
		console, demoPanels, err := startDemo()
		if err != nil {
			return err
		}
		defer console.Close()
		gate, read = access.NewDemo(console.Addr()), demoPanels
	} else {
		var err error
		if cfg, err = loadConfig(os.Getenv); err != nil {
			return err
		}
		store, err := access.Open(cfg.data, cfg.admin)
		if err != nil {
			return err
		}
		gate = access.New(cfg.login, store, log)
	}
	// Before contacting the console: a second copy of this program must stop here.
	listener, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, gate, read, listener, log)
}

func main() {
	demo := flag.Bool("demo", false, "use a simulated console, without settings and without a login")
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// Closing the console window on Windows arrives as SIGTERM. A second Ctrl+C
	// does nothing, because held buttons must be released first.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *demo, log)
	stop()
	if err != nil {
		log.Error("stopped", "error", err)
		os.Exit(1)
	}
}
