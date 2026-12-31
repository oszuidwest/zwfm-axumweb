// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/discover"
	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
	"github.com/oszuidwest/zwfm-axumweb/lab/rack"
)

type message map[string]any

type browser struct {
	t    *testing.T
	page string // address of the program
	conn *websocket.Conn
	seen []message // everything received so far
}

// begin starts the program for the console at the address that console returns, and
// connects a browser. stop ends the program and waits for that.
func begin(t *testing.T, cfg config, console func() string, db *database, log io.Writer) (b *browser, stop func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, cfg, access.NewDemo(), console, db.read, listener, slog.New(slog.NewTextHandler(log, nil)))
	}()
	conn, _, err := websocket.Dial(t.Context(), "ws://"+listener.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(-1)
	t.Cleanup(func() { conn.CloseNow() })
	return &browser{t: t, page: "http://" + listener.Addr().String(), conn: conn}, func() {
		t.Helper()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func (b *browser) send(text string) {
	b.t.Helper()
	if err := b.conn.Write(b.t.Context(), websocket.MessageText, []byte(text)); err != nil {
		b.t.Fatal(err)
	}
}

// wait reads frames until one message matches.
func (b *browser) wait(what string, match func(message) bool) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.t.Context(), 20*time.Second)
	defer cancel()
	for {
		_, data, err := b.conn.Read(ctx)
		if err != nil {
			b.t.Fatalf("waiting for %s: %v", what, err)
		}
		var list []message
		if err := json.Unmarshal(data, &list); err != nil {
			b.t.Fatal(err)
		}
		b.seen = append(b.seen, list...)
		if slices.ContainsFunc(list, match) {
			return
		}
	}
}

// ownPort returns a port that the system does not give to others while it is closed
// for a moment.
func ownPort(n int) int { return 10000*n + os.Getpid()%2700 } // Linux gives out 32768 and up

// talkback waits until the talkback of module 1 is on or off.
func talkback(t *testing.T, console *rack.Rack, want bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); console.Module(1).Talkback != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("talkback on the console is not %v", want)
		}
	}
}

// The console is off at first, comes up later and restarts while a browser holds the
// talkback button of module 1. The program stops while it is held again.
func TestFromNoConsoleToPoliteStop(t *testing.T) {
	t.Parallel()
	console, err := rack.Start(context.Background(), rack.Options{
		Addr: fmt.Sprintf("127.0.0.1:%d", ownPort(2)), Panels: rack.Panels(1, false, false), RequestHold: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	db := &database{err: errors.New("console is off")}
	b, stop := begin(t, config{refreshEvery: 50 * time.Millisecond}, console.Addr, db, io.Discard)
	b.wait("not-found", func(m message) bool { return m["problem"] == "not-found" })
	fader := faderPanel(101, "Modules 1-4")
	fader.Top = 10
	db.set(nil, fader)
	var panels any
	b.wait("button text", func(m message) bool {
		if m["t"] == "panels" {
			panels = m["v"]
		}
		return m["t"] == "label" && m["n"] == 1.0 && m["v"] == "Talk"
	})
	want := []any{map[string]any{"n": 1.0, "kind": "fader", "title": "Modules 1-4", "configured": true, "top": 10.0}}
	if !reflect.DeepEqual(panels, want) {
		t.Errorf("panels %v, want %v", panels, want)
	}
	hold := func() {
		t.Helper()
		b.valueOf(1)
		b.send(`{"t":"operate","v":true}`)
		b.send(`{"t":"sensor","n":1,"o":1044,"v":1}`)
		talkback(t, console, true)
	}
	hold()

	// Like the page: repeat what is held. The moving fader makes the bridge notice at
	// once that the console is gone.
	go func() {
		for position := 1; t.Context().Err() == nil; position++ {
			fader := fmt.Sprintf(`{"t":"sensor","n":1,"o":1104,"v":%d}`, position)
			for _, text := range []string{`{"t":"sensor","n":1,"o":1044,"v":1}`, fader} {
				_ = b.conn.Write(t.Context(), websocket.MessageText, []byte(text))
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()

	// The bridge still has to settle the held button when the console is back, so a
	// change waits for that.
	restarted := make(chan error, 1)
	go func() { restarted <- console.Restart(2 * time.Second) }()
	b.wait("loss of the console", func(m message) bool { return m["rack"] == false })
	lost := len(b.seen)
	fader.Title = "New"
	db.set(nil, fader)
	if err := <-restarted; err != nil {
		t.Fatal(err)
	}
	b.wait("new title", func(m message) bool { return m["t"] == "panels" })
	if !slices.ContainsFunc(b.seen[lost:], func(m message) bool { return m["rack"] == true }) {
		t.Error("the change did not wait for the old connection")
	}
	hold()

	stopping := time.Now()
	stop()
	if d := time.Since(stopping); d > 10*time.Second { // Docker waits no longer
		t.Errorf("stopping took %v", d)
	}
	talkback(t, console, false)
}

// database is what the console says about its panels. Tests change it.
type database struct {
	mu     sync.Mutex
	panels []discover.Panel
	err    error
	reads  int
}

func (d *database) read(context.Context, string) ([]discover.Panel, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	return slices.Clone(d.panels), d.err
}

func (d *database) set(err error, panels ...discover.Panel) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.panels, d.err, d.reads = panels, err, 0
}

// readOften waits until the program has read the same answer several times.
func (d *database) readOften(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		reads := d.reads
		d.mu.Unlock()
		if reads >= 5 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("panels were read %d times", reads)
		}
	}
}

func faderPanel(unique uint16, title string) discover.Panel {
	return discover.Panel{Kind: "fader", Unique: unique, Firmware: 2, Title: title, Configured: true, Labels: map[uint16]string{1044: "Talk"}}
}

// titles returns the panel titles of every "panels" message.
func (b *browser) titles() []string {
	var list []string
	for _, m := range b.seen {
		if m["t"] == "panels" {
			titles := []string{}
			for _, p := range m["v"].([]any) {
				titles = append(titles, p.(map[string]any)["title"].(string))
			}
			list = append(list, strings.Join(titles, ", "))
		}
	}
	return list
}

// valueOf waits for a value of a panel: the console knows the panel and sends to it.
func (b *browser) valueOf(panel float64) {
	b.t.Helper()
	b.wait("value", func(m message) bool { return m["t"] == "set" && m["n"] == panel })
}

func TestPanelsAreNeverFinal(t *testing.T) {
	t.Parallel()
	console, err := rack.Start(context.Background(), rack.Options{Panels: rack.Panels(2, false, false), RequestHold: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	var log bytes.Buffer // read only after stop
	db := &database{}
	b, stop := begin(t, config{localPort: ownPort(1), refreshEvery: 20 * time.Millisecond}, console.Addr, db, &log)
	want := []string{""} // no panels at first
	check := func(step string) {
		t.Helper()
		if got := b.titles(); !slices.Equal(got, want) {
			t.Fatalf("%s: panels %q, want %q", step, got, want)
		}
	}

	// The console has just started: nothing, and then a panel without functions.
	b.wait("no-panels", func(m message) bool { return m["problem"] == "no-panels" })
	empty := faderPanel(101, "A")
	empty.Configured = false
	db.set(nil, empty)
	time.Sleep(1500 * time.Millisecond) // a read or two
	a := faderPanel(101, "A")
	db.set(nil, a)
	b.valueOf(1)
	want = append(want, "A")
	check("list fills later")

	// A panel that appears later.
	second := faderPanel(102, "B")
	db.set(nil, a, second)
	b.valueOf(2)
	want = append(want, "A, B")
	check("new panel")

	// Nothing that needs a new connection. The answer to the request comes after
	// any "panels" message.
	quiet := func(step string) {
		t.Helper()
		db.readOften(t)
		b.send(`{"t":"operate","v":true}`)
		b.wait(step, func(m message) bool { return m["operating"] == true })
		b.send(`{"t":"operate","v":false}`)
		b.wait(step, func(m message) bool { return m["operating"] == false })
		check(step)
	}
	db.set(nil, a, second)
	quiet("same list")
	db.set(nil, second)
	quiet("one panel missing")
	db.set(nil)
	quiet("empty list")
	db.set(errors.New("database is gone"))
	quiet("error")

	// A change while someone holds the talkback button of module 1.
	b.send(`{"t":"operate","v":true}`)
	b.send(`{"t":"sensor","n":1,"o":1044,"v":1}`)
	talkback(t, console, true)
	db.set(nil, faderPanel(101, "New")) // B is missing at this moment
	b.wait("the reason", func(m message) bool { return m["t"] == "notice" && m["v"] == "changed" })
	talkback(t, console, false)
	b.valueOf(2)
	want = append(want, "New, B")
	check("change while operating")

	stop()
	if strings.Contains(log.String(), "is not free") {
		t.Error("connected again before the old connection was closed")
	}
	if n := strings.Count(log.String(), "database is gone"); n != 1 {
		t.Errorf("error is in the log %d times, want once", n)
	}
}

// A manager fills in the address of the console, and later another one.
func TestAddressChanges(t *testing.T) {
	t.Parallel()
	var consoles []*rack.Rack
	for range 2 {
		console, err := rack.Start(context.Background(), rack.Options{Panels: rack.Panels(1, false, false), RequestHold: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(console.Close)
		consoles = append(consoles, console)
	}
	db := &database{}
	db.set(nil, faderPanel(101, "A"))
	var address atomic.Pointer[string]
	address.Store(new(""))
	b, stop := begin(t, config{localPort: ownPort(3), refreshEvery: time.Minute}, func() string { return *address.Load() }, db, io.Discard)
	b.wait("no address yet", func(m message) bool { return m["problem"] == "no-address-set" })
	for i, console := range consoles {
		address.Store(new(console.Addr()))
		if i > 0 {
			b.wait("the reason", func(m message) bool { return m["t"] == "notice" && m["v"] == "changed" })
			talkback(t, consoles[i-1], false)
		}
		b.valueOf(1)
		b.send(`{"t":"operate","v":true}`)
		b.send(`{"t":"sensor","n":1,"o":1044,"v":1}`)
		talkback(t, console, true)
	}
	stop()
	talkback(t, consoles[1], false)
}

// Another program sees on /state that a microphone opens, with the red light.
func TestStateOfTheConsole(t *testing.T) {
	t.Parallel()
	panels := append(rack.Panels(1, false, true), rack.Panel{Kind: "fader", Unique: 150}) // the last one is not set up
	console, err := rack.Start(context.Background(), rack.Options{Panels: panels, RequestHold: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	db := &database{}
	for _, p := range console.Panels() {
		db.panels = append(db.panels, discover.Panel(p))
	}
	b, stop := begin(t, config{state: "key", refreshEvery: time.Minute}, console.Addr, db, io.Discard)
	defer stop()
	b.wait("the console", func(m message) bool { return m["t"] == "status" && m["rack"] == true })
	console.Change(1, func(m *rack.Module) { m.On = true; m.SetFader(1023) })

	want := `{"console":true,"problem":"","red_lights":[true,false,false,false,false,false,false,false],"strips":[` +
		`{"panel":"Modules 1-4","display":["Mod 1","Mic 1"],"open":true,"level":-0.1,"lit":["PGM","ON"]},`
	body := ""
	for deadline := time.Now().Add(5 * time.Second); !strings.HasPrefix(body, want); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("got  %s\nwant %s...", body, want)
		}
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, b.page+"/state", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer key")
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		body = string(data)
	}
	if n := strings.Count(body, `"panel"`); n != 4 {
		t.Errorf("%d strips, want the four of the panel that is set up: %s", n, body)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, change, value, want string }{
		{"complete", "", "", ""},
		{"tenant in capitals", "AXUMWEB_TENANT_ID", "ABCDEF00-0000-0000-0000-000000000001", ""},
		{"no first manager", "AXUMWEB_ADMIN", "", "set AXUMWEB_ADMIN"},
		{"no secret", "AXUMWEB_CLIENT_SECRET", "", "set AXUMWEB_CLIENT_SECRET"},
		{"every Microsoft account", "AXUMWEB_TENANT_ID", "common", "AXUMWEB_TENANT_ID"},
		{"key for the state", "AXUMWEB_STATE_KEY", strings.Repeat("x", minStateKey), ""},
		{"short key for the state", "AXUMWEB_STATE_KEY", strings.Repeat("x", minStateKey-1), "AXUMWEB_STATE_KEY"},
		{"account name", "AXUMWEB_ADMIN", "boss@example.org", "AXUMWEB_ADMIN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				"AXUMWEB_TENANT_ID": entra.Tenant, "AXUMWEB_CLIENT_ID": "id", "AXUMWEB_CLIENT_SECRET": "x", "AXUMWEB_ADMIN": entra.Tenant,
			}
			env[tt.change] = tt.value
			cfg, err := loadConfig(func(name string) string { return env[name] })
			if tt.want == "" {
				if err != nil || cfg.listen != defaultListen || cfg.login.Tenant != strings.ToLower(cfg.login.Tenant) || cfg.state != env["AXUMWEB_STATE_KEY"] {
					t.Errorf("got %+v, %v", cfg, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %v, want one about %q", err, tt.want)
			}
		})
	}
}
