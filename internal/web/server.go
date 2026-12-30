// SPDX-License-Identifier: GPL-2.0-only

// Package web serves the page and lets one browser at a time operate the console.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
)

//go:embed static
var static embed.FS

// Labels holds the button texts by panel number and object.
type Labels map[int]map[uint16]string

type key struct {
	panel  int
	object uint16
}

// Messages to the browser. A frame is always a list of these.
type (
	panelsMessage struct {
		T string         `json:"t"`
		V []bridge.Panel `json:"v"`
	}
	statusMessage struct {
		T         string `json:"t"`
		Rack      bool   `json:"rack"`
		Operating bool   `json:"operating"`
		Busy      bool   `json:"busy"`
		Problem   string `json:"problem"`
	}
	valueMessage struct { // "label" or "set"
		T string `json:"t"`
		N int    `json:"n"`
		O uint16 `json:"o"`
		V any    `json:"v"`
	}
	noticeMessage struct {
		T string `json:"t"`
		V string `json:"v"`
	}
	aliveMessage struct {
		T string `json:"t"`
	}
)

// source is a console with its panels.
type source struct {
	surface bridge.Surface
	kinds   map[int]string // panel number to kind
	hello   []any          // panels and labels, the first messages for every browser
}

func newSource(surface bridge.Surface, labels Labels) *source {
	panels := surface.Panels()
	if panels == nil {
		panels = []bridge.Panel{} // the page expects a list, not null
	}
	src := &source{surface: surface, kinds: map[int]string{}, hello: []any{panelsMessage{"panels", panels}}}
	for _, p := range panels {
		src.kinds[p.N] = p.Kind
		for object, text := range labels[p.N] {
			if !isCard(p.Kind, object) {
				src.hello = append(src.hello, valueMessage{"label", p.N, object, text})
			}
		}
	}
	return src
}

// request is a message from the browser: "operate" or "sensor".
type request struct {
	T        string `json:"t"`
	N        int    `json:"n"`
	O        uint16 `json:"o"`
	V        any    `json:"v"`
	Password string `json:"password"`
	Takeover bool   `json:"takeover"`
}

// Server connects browsers to the console.
type Server struct {
	password string // empty means view-only
	log      *slog.Logger
	mux      *http.ServeMux

	ctx      context.Context // ends when the server closes
	cancel   context.CancelFunc
	handlers sync.WaitGroup

	// Time limits. Only tests change them.
	flushEvery time.Duration
	writeWait  time.Duration
	pingEvery  time.Duration // together with pongWait below 10 seconds
	pongWait   time.Duration
	aliveEvery time.Duration
	idleAfter  time.Duration
	holdWait   time.Duration // the browser repeats every half second what is held
	wrongWait  time.Duration

	// mu is held while calling a Surface, so nothing can overtake a release. The
	// Surface may hold its own lock while it calls client.update, which therefore
	// only takes client.mu.
	mu       sync.Mutex
	source   *source
	clients  map[*client]struct{}
	operator *client
	wrong    map[string]attempts // by host
}

// New prepares the server. Without a password nobody can operate.
func New(surface bridge.Surface, password string, labels Labels, log *slog.Logger) *Server {
	s := &Server{
		password:   password,
		log:        log,
		mux:        http.NewServeMux(),
		source:     newSource(surface, labels),
		flushEvery: 50 * time.Millisecond,
		writeWait:  5 * time.Second,
		pingEvery:  4 * time.Second,
		pongWait:   4 * time.Second,
		aliveEvery: 2 * time.Second,
		idleAfter:  2 * time.Minute,
		holdWait:   1500 * time.Millisecond,
		wrongWait:  time.Second,
		clients:    map[*client]struct{}{},
		wrong:      map[string]attempts{},
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	page, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // only possible with an invalid path above
	}
	files := http.FileServerFS(page)
	s.mux.HandleFunc("GET /ws", s.serveSocket)
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache") // a new version must show at once
		files.ServeHTTP(w, r)
	})
	return s
}

// Use switches to another surface. Connected browsers stay connected and get the
// new panels, labels and values. Operating ends, because a button on the page may
// do something else from now on.
func (s *Server) Use(surface bridge.Surface, labels Labels) {
	src := newSource(surface, labels)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setOperator(nil, "changed") // releases through the old surface
	s.source = src
	for c := range s.clients {
		c.unsubscribe()
		c.follow(src)
	}
}

// ServeHTTP serves the page and /ws.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !ownName(r.Host) {
		http.Error(w, "Open this page with the IP address of the computer it runs on.", http.StatusMisdirectedRequest)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// ownName refuses names that somebody on the internet can own. Such a name can point to
// this computer, and then a web site could read the console through the browser of a
// visitor (DNS rebinding).
func ownName(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return true
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(strings.ToLower(host), ".local")
}

// Close releases pressed buttons and disconnects every browser.
func (s *Server) Close() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.handlers.Wait()
}

// hostOf returns the address without the port. For IPv6 it is the first half: a computer
// can pick any address with the same first half.
func hostOf(remote string) string {
	peer, err := netip.ParseAddrPort(remote)
	if err != nil {
		return remote
	}
	host := peer.Addr().Unmap()
	if host.Is6() {
		half, _ := host.Prefix(64)
		return half.String()
	}
	return host.String()
}

func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil) // refuses pages from another origin
	if err != nil {
		s.log.Warn("browser refused", "browser", r.RemoteAddr, "error", err)
		return
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(4096)

	c := &client{
		conn:    conn,
		addr:    r.RemoteAddr,
		host:    hostOf(r.RemoteAddr),
		wake:    make(chan struct{}, 1),
		gone:    make(chan struct{}, 1),
		pressed: map[key]time.Time{},
		sets:    map[key]any{},
	}
	if !s.join(c) {
		return
	}
	defer s.handlers.Done()
	s.log.Info("browser connected", "browser", c.addr)

	ctx, cancel := context.WithCancelCause(s.ctx)
	var wg sync.WaitGroup
	wg.Go(func() { cancel(fmt.Errorf("stopped reading: %w", s.write(ctx, c))) })
	wg.Go(func() { cancel(fmt.Errorf("stopped answering: %w", s.ping(ctx, c))) })
	wg.Go(func() { s.watch(ctx, c) })
	cancel(s.read(ctx, c))
	s.leave(c) // before the cleanup below, which can take a moment
	s.log.Info("browser gone", "browser", c.addr, "reason", context.Cause(ctx))
	wg.Wait()
}

// read handles messages from the browser until the connection ends.
func (s *Server) read(ctx context.Context, c *client) error {
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return err
		}
		var m request
		err = json.Unmarshal(data, &m)
		switch {
		case err == nil && m.T == "operate":
			s.operate(c, m)
		case err == nil && m.T == "sensor":
			s.sensor(c, m)
		default: // without the content, which may hold the password
			s.log.Warn("unknown message ignored", "browser", c.addr)
		}
	}
}

// write sends what the browser has to hear, bundled.
func (s *Server) write(ctx context.Context, c *client) error {
	alive := time.NewTicker(s.aliveEvery)
	defer alive.Stop()
	for {
		var messages []any
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.wake:
			messages = c.take()
		case <-alive.C:
			messages = append(c.take(), aliveMessage{"alive"})
		}
		if len(messages) == 0 {
			continue
		}
		if err := s.send(ctx, c, messages); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.flushEvery):
		}
	}
}

func (s *Server) send(ctx context.Context, c *client, messages []any) error {
	data, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.writeWait)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, data)
}

// ping returns when the browser no longer answers.
func (s *Server) ping(ctx context.Context, c *client) error {
	tick := time.NewTicker(s.pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		pong, cancel := context.WithTimeout(ctx, s.pongWait)
		err := c.conn.Ping(pong)
		cancel()
		if err != nil {
			return err
		}
	}
}
