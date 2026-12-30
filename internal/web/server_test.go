// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/mambanet-go"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

const (
	password = "test-password"
	wrongOne = "wrong-password-for-test"
)

type operation struct {
	panel  int
	object uint16
	value  float64
}

// fakeSurface holds its lock while calling subscribers, like a real bridge may.
type fakeSurface struct {
	mu         sync.Mutex
	state      bridge.State
	values     []bridge.Update
	subs       map[int]func(bridge.State, []bridge.Update)
	nextSub    int
	operations []operation
}

func (f *fakeSurface) Panels() []bridge.Panel {
	return []bridge.Panel{{N: 1, Kind: "fader", Title: "Modules 1-4", Configured: true, Top: 10}, {N: 2, Kind: "monitor", Title: "Monitor"}}
}

func (f *fakeSurface) Subscribe(sub func(bridge.State, []bridge.Update)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextSub
	f.nextSub++
	f.subs[id] = sub
	sub(f.state, f.values)
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.subs, id)
	}
}

func (f *fakeSurface) Sensor(panel int, object uint16, value float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations = append(f.operations, operation{panel, object, value})
	return nil
}

func (f *fakeSurface) publish(state bridge.State, updates ...bridge.Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
	for _, sub := range f.subs {
		sub(state, updates)
	}
}

func (f *fakeSurface) subscribers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs)
}

func (f *fakeSurface) sent() []operation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.operations)
}

type env struct {
	*Server
	surface *fakeSurface
	url     string
	log     *bytes.Buffer // read only after Close
}

func start(t *testing.T, password string, labels Labels, values ...bridge.Update) *env {
	t.Helper()
	e := &env{
		surface: &fakeSurface{state: bridge.State{Rack: true}, values: values, subs: map[int]func(bridge.State, []bridge.Update){}},
		log:     &bytes.Buffer{},
	}
	e.Server = New(e.surface, password, labels, slog.New(slog.NewTextHandler(e.log, nil)))
	h := httptest.NewServer(e.Server)
	t.Cleanup(h.Close)
	t.Cleanup(e.Close)
	e.url = "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"
	return e
}

type message struct {
	T         string `json:"t"`
	N         int    `json:"n"`
	O         uint16 `json:"o"`
	V         any    `json:"v"`
	Rack      bool   `json:"rack"`
	Operating bool   `json:"operating"`
	Busy      bool   `json:"busy"`
	Problem   string `json:"problem"`
}

type browser struct {
	t    *testing.T
	conn *websocket.Conn
	seen []message // everything received so far
}

func (e *env) dial(t *testing.T) *browser {
	t.Helper()
	conn, _, err := websocket.Dial(t.Context(), e.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(-1)
	t.Cleanup(func() { conn.CloseNow() })
	return &browser{t: t, conn: conn}
}

// frame reads one frame. Pings are only answered while reading.
func (b *browser) frame(ctx context.Context, what string) []message {
	b.t.Helper()
	_, data, err := b.conn.Read(ctx)
	if err != nil {
		b.t.Fatalf("waiting for %s: %v", what, err)
	}
	var list []message
	if err := json.Unmarshal(data, &list); err != nil {
		b.t.Fatalf("frame is not a list of messages: %v", err)
	}
	b.seen = append(b.seen, list...)
	return list
}

// until reads frames until one message matches. The time limit is for all frames
// together, because alive messages keep coming.
func (b *browser) until(what string, match func(message) bool) message {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.t.Context(), 5*time.Second)
	defer cancel()
	for {
		list := b.frame(ctx, what)
		if i := slices.IndexFunc(list, match); i >= 0 {
			return list[i]
		}
	}
}

func (b *browser) send(v map[string]any) {
	b.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := b.conn.Write(b.t.Context(), websocket.MessageText, data); err != nil {
		b.t.Fatal(err)
	}
}

func (b *browser) sensor(panel int, object uint16, value float64) {
	b.t.Helper()
	b.send(map[string]any{"t": "sensor", "n": panel, "o": object, "v": value})
}

// ask requests to operate and returns the answer: "operating" or the code of a notice.
func (b *browser) ask(password string, takeover bool) string {
	b.t.Helper()
	b.send(map[string]any{"t": "operate", "v": true, "password": password, "takeover": takeover})
	m := b.until("answer to operate", func(m message) bool {
		return m.T == "status" && m.Operating || m.T == "notice"
	})
	if m.T == "notice" {
		return m.V.(string)
	}
	return "operating"
}

func (b *browser) mustAnswer(want, password string, takeover bool) {
	b.t.Helper()
	if got := b.ask(password, takeover); got != want {
		b.t.Fatalf("answer %q, want %q", got, want)
	}
}

func (b *browser) mustOperate() {
	b.t.Helper()
	b.mustAnswer("operating", password, false)
}

// eventually waits for the operations the console received.
func (e *env) eventually(t *testing.T, limit time.Duration, want []operation) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !slices.Equal(e.surface.sent(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("console got %v, want %v", e.surface.sent(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFirstMessages(t *testing.T) {
	t.Parallel()
	labels := Labels{1: {1056: "PFL"}, 2: {1024: "CRM", 1087: "card"}, 9: {1024: "unknown panel"}}
	e := start(t, password, labels,
		bridge.Update{Panel: 1, Object: 1104, Value: 512.0},
		bridge.Update{Panel: 1, Object: 1024, Value: "PRESENT."},
		bridge.Update{Panel: 1, Object: 1087, Value: 1.0}, // an ordinary led on a fader panel
		bridge.Update{Panel: 2, Object: 1086, Value: 1.0},
		bridge.Update{Panel: 2, Object: 1087, Value: "name"},
		bridge.Update{Panel: 2, Object: 1088, Value: "code"},
	)
	b := e.dial(t)
	b.until("first values", func(m message) bool { return m.T == "set" })

	wantPanels := []any{
		map[string]any{"n": 1.0, "kind": "fader", "title": "Modules 1-4", "configured": true, "top": 10.0},
		map[string]any{"n": 2.0, "kind": "monitor", "title": "Monitor", "configured": false, "top": 0.0},
	}
	if !reflect.DeepEqual(b.seen[0].V, wantPanels) {
		t.Errorf("panels %v, want %v", b.seen[0].V, wantPanels)
	}
	var order []string
	labelled, sets := map[key]any{}, map[key]any{}
	for _, m := range b.seen {
		order = append(order, m.T)
		switch m.T {
		case "label":
			labelled[key{m.N, m.O}] = m.V
		case "set":
			sets[key{m.N, m.O}] = m.V
		}
	}
	if got, want := slices.Compact(order), []string{"panels", "label", "status", "set"}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	if want := map[key]any{{1, 1056}: "PFL", {2, 1024}: "CRM"}; !maps.Equal(labelled, want) {
		t.Errorf("labels %v, want %v", labelled, want)
	}
	if want := map[key]any{{1, 1104}: 512.0, {1, 1024}: "PRESENT.", {1, 1087}: 1.0}; !maps.Equal(sets, want) {
		t.Errorf("values %v, want %v", sets, want)
	}
	if i := slices.IndexFunc(b.seen, func(m message) bool { return m.T == "status" }); !b.seen[i].Rack || b.seen[i].Operating || b.seen[i].Busy {
		t.Errorf("first status %+v, want view mode with rack", b.seen[i])
	}
}

func TestViewModeSendsNothingToTheConsole(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, password, answer string }{
		{"with password", password, "wrong-password"},
		{"without password", "", "no-password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := start(t, tt.password, nil)
			e.wrongWait = 0
			b := e.dial(t)
			for range 2 { // before and after a refusal
				b.sensor(1, 1040, 1)
				// The answer proves that the server handled the operation above.
				b.mustAnswer(tt.answer, "", false)
			}
			if got := e.surface.sent(); len(got) != 0 {
				t.Errorf("console got %v", got)
			}
			e.Close()
			if !strings.Contains(e.log.String(), "view mode") {
				t.Error("ignored operation is not in the log")
			}
		})
	}
}

func TestOwnName(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	for host, want := range map[string]int{
		"127.0.0.1:8094": 200, "localhost:8094": 200, "192.0.2.7": 200, "[2001:db8::7]:8094": 200, "[2001:db8::7]": 200,
		"studio-pc:8094": 200, "Studio-PC.local:8094": 200,
		"example.com:8094": 421, "example.com": 421, "192.0.2.7.example.com:8094": 421, "local.example.com": 421,
	} {
		for _, path := range []string{"/", "/ws"} {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
			r.Host = host
			w := httptest.NewRecorder()
			e.ServeHTTP(w, r)
			if refused := w.Code == http.StatusMisdirectedRequest; refused != (want == 421) {
				t.Errorf("%s with host %q: status %d, want %d", path, host, w.Code, want)
			}
		}
	}
}

func TestHostOf(t *testing.T) {
	t.Parallel()
	for remote, want := range map[string]string{
		"192.0.2.7:5000":              "192.0.2.7",
		"[::ffff:192.0.2.7]:5000":     "192.0.2.7",
		"[2001:db8:1:2::7]:5000":      "2001:db8:1:2::/64",
		"[2001:db8:1:2:a:b:c:d]:5001": "2001:db8:1:2::/64",
		"[2001:db8:1:3::7]:5000":      "2001:db8:1:3::/64",
		"[fe80::7%en0]:5000":          "fe80::/64",
	} {
		if got := hostOf(remote); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", remote, got, want)
		}
	}
}

func TestWrongPasswordSlowsDown(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.wrongWait = time.Hour
	b := e.dial(t)
	b.mustAnswer("wrong-password", wrongOne, false)
	first := e.nextAttempt()
	b.mustAnswer("too-soon", password, false)
	e.dial(t).mustAnswer("too-soon", password, false) // a new connection must not help
	e.allowAttempt()
	b.mustAnswer("wrong-password", wrongOne, false)
	if second := e.nextAttempt(); second.Sub(first) < 30*time.Minute {
		t.Errorf("wait grew by %v only", second.Sub(first))
	}
	e.allowAttempt()
	b.mustOperate()
	e.Close()
	log := e.log.String()
	if !strings.Contains(log, "attempt=2") {
		t.Error("wrong password is not in the log as an attempt")
	}
	if strings.Contains(log, password) || strings.Contains(log, wrongOne) {
		t.Error("password in the log")
	}
}

// A browser that is already connected gets the panels when the console is found.
func TestConsoleIsFoundLater(t *testing.T) {
	t.Parallel()
	w := NewWaiting()
	s := New(w, password, nil, slog.New(slog.DiscardHandler))
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	t.Cleanup(s.Close)
	b := (&env{url: "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"}).dial(t)
	b.until("searching", func(m message) bool { return m.T == "status" && !m.Rack && m.Problem == "searching" })
	if list, ok := b.seen[0].V.([]any); b.seen[0].T != "panels" || !ok || len(list) != 0 {
		t.Errorf("first message %+v, want an empty list of panels", b.seen[0])
	}
	w.Report("not-found")
	b.until("not-found", func(m message) bool { return m.T == "status" && m.Problem == "not-found" })
	b.mustAnswer("no-console", password, false)

	w.mu.Lock()
	late := w.subscribers[0]
	w.mu.Unlock()
	b.seen = nil
	surface := &fakeSurface{
		state:  bridge.State{Rack: true},
		values: []bridge.Update{{Panel: 1, Object: 1104, Value: 512.0}},
		subs:   map[int]func(bridge.State, []bridge.Update){},
	}
	s.Use(surface, Labels{1: {1056: "PFL"}})
	late(bridge.State{Problem: "late"}, nil) // the old surface may still finish a call
	b.until("value", func(m message) bool { return m.T == "set" && m.V == 512.0 })

	var order []string
	var last message
	for _, m := range b.seen {
		order = append(order, m.T)
		if m.T == "status" {
			last = m
		}
	}
	if got, want := slices.Compact(order), []string{"panels", "label", "status", "set"}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
	if list := b.seen[0].V.([]any); len(list) != 2 {
		t.Errorf("%d panels, want 2", len(list))
	}
	if !last.Rack || last.Problem != "" || last.Operating {
		t.Errorf("last status %+v, want the new console in view mode", last)
	}
	b.mustOperate()
	b.sensor(1, 1104, 5)
	b.sensor(1, 1040, 1)
	(&env{surface: surface}).eventually(t, time.Second, []operation{{1, 1104, 5}, {1, 1040, 1}})

	// The panels change while button 1040 is held.
	next := &fakeSurface{subs: map[int]func(bridge.State, []bridge.Update){}}
	s.Use(next, nil)
	(&env{surface: surface}).eventually(t, 0, []operation{{1, 1104, 5}, {1, 1040, 1}, {1, 1040, 0}})
	b.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "changed" })
	b.sensor(1, 1040, 1)                        // a repeat that was on its way
	b.mustAnswer("no-console", password, false) // nobody operates a console that is not there yet
	if got := next.sent(); len(got) != 0 {
		t.Errorf("new console got %v", got)
	}
}

func TestConsoleDropsOutWhileAButtonIsHeld(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	b, other := e.dial(t), e.dial(t)
	b.mustOperate()
	b.sensor(1, 1044, 1)
	e.eventually(t, time.Second, []operation{{1, 1044, 1}})
	other.until("busy", func(m message) bool { return m.T == "status" && m.Busy })
	b.seen = nil

	// The bridge may hold its lock here, so publish must not wait for Server.mu.
	// The first status already has operating false; the loop below checks that.
	e.mu.Lock()
	e.surface.publish(bridge.State{Problem: "no-connection"})
	b.until("loss of the console", func(m message) bool { return m.T == "status" && !m.Rack })
	e.mu.Unlock()
	e.eventually(t, time.Second, []operation{{1, 1044, 1}, {1, 1044, 0}})
	other.until("nobody operates", func(m message) bool { return m.T == "status" && !m.Busy })
	b.mustAnswer("no-console", password, false)

	e.surface.publish(bridge.State{Rack: true})
	b.until("console back", func(m message) bool { return m.T == "status" && m.Rack })
	b.sensor(1, 1045, 1)                            // must be ignored
	b.mustAnswer("wrong-password", wrongOne, false) // proves that the operation above was handled
	e.eventually(t, time.Second, []operation{{1, 1044, 1}, {1, 1044, 0}})
	for _, m := range b.seen {
		if m.Operating {
			t.Errorf("browser was told it operates after the loss: %+v", m)
		}
		if m.T == "notice" && m.V != "no-console" && m.V != "wrong-password" {
			t.Errorf("unexpected notice %v", m.V)
		}
	}
}

func (e *env) nextAttempt() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.wrong["127.0.0.1"].next
}

func (e *env) allowAttempt() {
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.wrong["127.0.0.1"]
	a.next = time.Now()
	e.wrong["127.0.0.1"] = a
}

func TestTakeover(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.wrongWait = 0
	first, second := e.dial(t), e.dial(t)
	first.mustOperate()
	first.sensor(1, 1040, 1)
	e.eventually(t, time.Second, []operation{{1, 1040, 1}})

	second.mustAnswer("busy", password, false)
	second.mustAnswer("wrong-password", wrongOne, true)
	second.mustAnswer("operating", password, true)
	second.sensor(1, 1041, 1)
	if m := first.until("loss of control", func(m message) bool { return m.T == "status" && !m.Operating }); !m.Busy {
		t.Errorf("first browser was told %+v", m)
	}
	if first.seen[len(first.seen)-1].V != "taken-over" {
		first.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "taken-over" })
	}
	first.sensor(1, 1042, 1)                  // must be ignored
	first.mustAnswer("busy", password, false) // proves that the operation above was handled
	second.sensor(1, 1041, 0)
	// The release of the first browser comes before anything of the second.
	e.eventually(t, time.Second, []operation{{1, 1040, 1}, {1, 1040, 0}, {1, 1041, 1}, {1, 1041, 0}})
}

func TestRelease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		limit time.Duration
		end   func(*testing.T, *env, *browser)
	}{
		{name: "connection lost", end: func(_ *testing.T, _ *env, b *browser) { b.conn.CloseNow() }},
		{name: "page closed", end: func(_ *testing.T, _ *env, b *browser) { go b.conn.Close(websocket.StatusGoingAway, "") }},
		{name: "stops operating", end: func(_ *testing.T, _ *env, b *browser) { b.send(map[string]any{"t": "operate", "v": false}) }},
		{name: "taken over", end: func(t *testing.T, e *env, _ *browser) { e.dial(t).ask(password, true) }},
		{name: "server stops", end: func(_ *testing.T, e *env, _ *browser) { e.Close() }},
		// With the real time limits. Nobody reads, so pings stay unanswered.
		{name: "no longer answers", limit: 10 * time.Second, end: func(*testing.T, *env, *browser) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := start(t, password, nil)
			e.holdWait = time.Hour // must not be what releases the button
			b := e.dial(t)
			b.mustOperate()
			want := []operation{
				{1, 1041, 1}, {1, 1041, 0}, // already released
				{1, 1104, 1}, // a fader position
				{1, 1032, 1}, // an encoder step
				{2, 1079, 1}, // still pressed
			}
			for _, o := range want {
				b.sensor(o.panel, o.object, o.value)
			}
			e.eventually(t, 900*time.Millisecond, want)
			tt.end(t, e, b)
			e.eventually(t, max(tt.limit, 2*time.Second), append(want, operation{2, 1079, 0}))
		})
	}
}

func TestOperationsKeepControl(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.idleAfter = 600 * time.Millisecond
	b := e.dial(t)
	b.mustOperate()
	var want []operation
	for i := range 12 { // twice the limit
		b.sensor(1, 1104, float64(i))
		want = append(want, operation{1, 1104, float64(i)})
		time.Sleep(100 * time.Millisecond)
	}
	e.eventually(t, time.Second, want)
	b.until("end of operating", func(m message) bool { return m.T == "status" && !m.Operating })
	if b.seen[len(b.seen)-1].V != "idle" {
		b.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "idle" })
	}
}

func TestHeldButtonKeepsControl(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.idleAfter = 300 * time.Millisecond
	b := e.dial(t)
	b.mustOperate()
	for range 9 { // three times the limit
		b.sensor(1, 1044, 1)
		time.Sleep(100 * time.Millisecond)
	}
	b.sensor(1, 1044, 0)
	b.sensor(1, 1104, 9) // only reaches the console while operating
	e.eventually(t, time.Second, []operation{{1, 1044, 1}, {1, 1044, 0}, {1, 1104, 9}})
	b.until("end after the release", func(m message) bool { return m.T == "notice" && m.V == "idle" })
}

// The page repeats every half second what is held. The console must not get the repeats,
// and one button without them is enough to end operating, although the page still
// answers and repeats another button. With the real time limits.
func TestHeldButtonNeedsRepeats(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	b := e.dial(t)
	b.mustOperate()
	var last time.Time
	for i := range 7 {
		b.sensor(1, 1044, 1)
		if i < 5 {
			b.sensor(2, 1079, 1)
			last = time.Now()
		}
		if i < 6 {
			time.Sleep(500 * time.Millisecond)
		}
	}
	pressed := []operation{{1, 1044, 1}, {2, 1079, 1}}
	e.eventually(t, 0, pressed)
	b.until("end of operating", func(m message) bool { return m.T == "status" && !m.Operating })
	if d := time.Since(last); d > 2*time.Second {
		t.Errorf("released after %v", d)
	}
	got := e.surface.sent()
	slices.SortFunc(got[2:], func(a, b operation) int { return a.panel - b.panel })
	if want := slices.Concat(pressed, []operation{{1, 1044, 0}, {2, 1079, 0}}); !slices.Equal(got, want) {
		t.Errorf("console got %v, want %v", got, want)
	}
}

// The page gives up after 5 seconds of silence.
func TestAliveOnAQuietConnection(t *testing.T) {
	t.Parallel()
	b := start(t, password, nil).dial(t)
	b.until("status", func(m message) bool { return m.T == "status" })
	begin := time.Now()
	for range 2 {
		b.until("alive", func(m message) bool { return m.T == "alive" })
	}
	if d := time.Since(begin); d > 5*time.Second {
		t.Errorf("two alive messages took %v", d)
	}
}

func TestSlowBrowser(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.pingEvery = time.Hour // only the blocked write may end the connection
	e.writeWait = time.Second
	e.dial(t) // never reads
	healthy := e.dial(t)
	big := strings.Repeat("x", 1<<20)
	deadline := time.Now().Add(20 * time.Second)
	for i := 0; e.surface.subscribers() == 2; i++ {
		if time.Now().After(deadline) {
			t.Fatal("slow browser is still connected")
		}
		begin := time.Now()
		e.surface.publish(bridge.State{Rack: true}, bridge.Update{Panel: 1, Object: 1024, Value: big}, bridge.Update{Panel: 1, Object: 1104, Value: float64(i)})
		if d := time.Since(begin); d > e.writeWait/2 {
			t.Fatalf("console side was held up for %v", d)
		}
		begin = time.Now()
		healthy.until("value", func(m message) bool { return m.T == "set" && m.V == float64(i) })
		if d := time.Since(begin); d > e.writeWait*3/4 {
			t.Fatalf("other browser was held up for %v", d)
		}
	}
	if n := e.surface.subscribers(); n != 1 {
		t.Errorf("%d browsers left, want the healthy one", n)
	}
}

func TestChangesAreBundled(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	e.aliveEvery = time.Hour // only count changes
	b := e.dial(t)
	b.until("status", func(m message) bool { return m.T == "status" })
	const last = 1000
	begin := time.Now()
	go func() {
		for i := range last + 1 {
			e.surface.publish(bridge.State{Rack: true}, bridge.Update{Panel: 1, Object: 1104, Value: float64(i)})
			time.Sleep(500 * time.Microsecond)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	previous := -1.0
	for frames := 1; ; frames++ {
		list := b.frame(ctx, "values")
		if limit := int(time.Since(begin)/(50*time.Millisecond)) + 2; frames > limit {
			t.Fatalf("%d frames in %v", frames, time.Since(begin))
		}
		if len(list) != 1 {
			t.Fatalf("%d messages for one object in one frame", len(list))
		}
		v := list[0].V.(float64)
		if v <= previous {
			t.Fatalf("value %v after %v", v, previous)
		}
		if previous = v; v == last {
			return
		}
	}
}

func TestShortLossOfTheConsoleIsVisible(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	b := e.dial(t)
	b.until("status", func(m message) bool { return m.T == "status" })
	b.seen = nil
	e.surface.publish(bridge.State{Rack: true}, bridge.Update{Panel: 1, Object: 1105, Value: 9.0})
	e.surface.publish(bridge.State{Problem: "no-connection"})
	e.surface.publish(bridge.State{Rack: true}, bridge.Update{Panel: 1, Object: 1104, Value: 7.0})
	b.until("new value", func(m message) bool { return m.T == "set" && m.O == 1104 })
	var racks []bool
	for i, m := range b.seen {
		if m.T == "status" {
			racks = append(racks, m.Rack)
		}
		if m.O == 1105 && slices.Contains(racks, true) {
			t.Errorf("message %d is a stale value", i)
		}
	}
	if !slices.Equal(racks, []bool{false, true}) {
		t.Errorf("rack went %v, want false and then true", racks)
	}
}

func TestCardReaderIsNeverForwarded(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	b := e.dial(t)
	b.sensor(2, 1087, 1) // in view mode
	b.mustOperate()
	for object := uint16(1086); object <= 1088; object++ {
		b.sensor(2, object, 1)
	}
	b.sensor(1, 1086, 0) // a led on a fader panel: up to the bridge
	e.eventually(t, time.Second, []operation{{1, 1086, 0}})
	e.Close()
	for _, secret := range []string{"1086", "1087", "1088", password} {
		if strings.Contains(e.log.String(), secret) {
			t.Errorf("%s is in the log", secret)
		}
	}
}

func TestOtherOriginIsRefused(t *testing.T) {
	t.Parallel()
	e := start(t, password, nil)
	conn, response, err := websocket.Dial(t.Context(), e.url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://other.example"}}})
	if err == nil {
		conn.CloseNow()
		t.Fatal("page from another origin was accepted")
	}
	if response == nil || response.StatusCode != http.StatusForbidden {
		t.Errorf("refused with %v, want 403", err)
	}
}

// The button numbers in this package must equal the object tables.
func TestButtonsMatchThePanels(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"fader", "monitor"} {
		for _, firmware := range []byte{1, 2} {
			kind, ok := panel.Lookup(name, firmware)
			if !ok {
				t.Fatalf("no table for %s firmware %d", name, firmware)
			}
			for i, o := range kind.Objects {
				number := mambanet.FirstObject + uint16(i)
				if got := isCard(name, number); got != kind.Private(number) {
					t.Errorf("%s firmware %d: isCard(%d) is %v", name, firmware, number, got)
				}
				want := o.Sensor.Type == mambanet.State && !kind.Private(number)
				if got := isButton(name, number); got != want {
					t.Errorf("%s firmware %d: isButton(%d) is %v", name, firmware, number, got)
				}
			}
		}
	}
}
