// SPDX-License-Identifier: GPL-2.0-only

// Package web serves the page and lets one browser at a time operate the console.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/internal/panel"
)

//go:embed static pages
var embedded embed.FS // static is served as it is, the program fills in the pages

// statusLogin closes the connection of somebody who is not logged in, or no longer.
const statusLogin websocket.StatusCode = 4401

// Labels holds the button texts by panel number and object.
type Labels map[int]map[uint16]string

type key struct {
	panel  int
	object uint16
}

// Messages to the browser. A frame is always a list of these.
type (
	meMessage struct {
		T       string      `json:"t"`
		Name    string      `json:"name"`
		Role    access.Role `json:"role"`
		Station string      `json:"station"`
		Color   string      `json:"color"`
		Demo    bool        `json:"demo"` // without a login, so nobody can log out
	}
	peopleMessage struct {
		T string    `json:"t"`
		V []visitor `json:"v"`
	}
	visitor struct {
		Name      string `json:"name"`
		Operating bool   `json:"operating"`
		You       bool   `json:"you"` // whose browser this is
	}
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
	touchMessage struct {
		T    string `json:"t"`
		N    int    `json:"n"`
		O    uint16 `json:"o"`
		V    bool   `json:"v"`
		Name string `json:"name"`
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
			if !panel.Hidden(p.Kind, object) {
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
	Takeover bool   `json:"takeover"`
}

// Server connects browsers to the console.
type Server struct {
	gate    *access.Gate
	log     *slog.Logger
	handler http.Handler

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

	// mu is held while calling a Surface, so nothing can overtake a release. The
	// Surface may hold its own lock while it calls client.update, which therefore
	// only takes client.mu.
	mu       sync.Mutex
	source   *source
	clients  map[*client]struct{}
	operator *client
}

// New prepares the server. gate decides who gets in and who may operate.
func New(surface bridge.Surface, gate *access.Gate, labels Labels, log *slog.Logger) *Server {
	s := &Server{
		gate:       gate,
		log:        log,
		source:     newSource(surface, labels),
		flushEvery: 50 * time.Millisecond,
		writeWait:  5 * time.Second,
		pingEvery:  4 * time.Second,
		pongWait:   4 * time.Second,
		aliveEvery: 2 * time.Second,
		idleAfter:  2 * time.Minute,
		holdWait:   1500 * time.Millisecond,
		clients:    map[*client]struct{}{},
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.handler = http.NewCrossOriginProtection().Handler(s.routes()) // no changes from another site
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

// Close releases pressed buttons and disconnects every browser.
func (s *Server) Close() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.handlers.Wait()
}

func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil) // refuses pages from another origin
	if err != nil {
		s.log.Warn("browser refused", "browser", r.RemoteAddr, "error", err)
		return
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(4096)

	token := s.gate.Token(r)
	user, ok := s.gate.Check(token)
	if !ok {
		_ = conn.Close(statusLogin, "log in")
		return
	}
	c := &client{
		conn:    conn,
		token:   token,
		user:    user,
		addr:    r.RemoteAddr,
		wake:    make(chan struct{}, 1),
		gone:    make(chan struct{}, 1),
		pressed: map[key]time.Time{},
		me:      s.who(user),
		meDue:   true,
		sets:    map[key]any{},
		touches: map[key]touchMessage{},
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
		default:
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

// who returns what the page shows about its user.
func (s *Server) who(user access.User) meMessage {
	settings := s.gate.Store().Settings()
	return meMessage{"me", user.Name, user.Role, settings.Station, settings.Color, s.gate.Demo()}
}

// ping returns when the browser no longer answers or its user may not watch any more.
func (s *Server) ping(ctx context.Context, c *client) error {
	tick := time.NewTicker(s.pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		if !s.recheck(c) {
			_ = c.conn.Close(statusLogin, "log in")
			return errors.New("no longer logged in")
		}
		pong, cancel := context.WithTimeout(ctx, s.pongWait)
		err := c.conn.Ping(pong)
		cancel()
		if err != nil {
			return err
		}
	}
}
