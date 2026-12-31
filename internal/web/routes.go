// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
)

const maxBody = 4096

var loginPage = template.Must(template.ParseFS(static, "static/login.html"))

type forUser func(w http.ResponseWriter, r *http.Request, user access.User)

func (s *Server) routes() {
	page, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // only possible with an invalid path above
	}
	files := http.FileServerFS(page)

	// Without a login. These files say nothing about the console.
	for _, name := range []string{"/css/app.css", "/js/objects.js", "/js/texts.js", "/js/login.js"} {
		s.mux.Handle("GET "+name, files)
	}
	s.mux.HandleFunc("GET /login", s.serveLogin)
	if !s.gate.Demo() {
		s.mux.HandleFunc("GET /login/start", s.gate.Start)
		s.mux.HandleFunc("GET /login/callback", func(w http.ResponseWriter, r *http.Request) {
			to := "/"
			if problem := s.gate.Finish(w, r); problem != "" {
				to = "/login?problem=" + problem
			}
			http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // to is a path of this page
		})
		s.mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
			s.gate.Logout(w, r)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		})
	}

	// For everybody who is logged in.
	s.mux.HandleFunc("GET /{$}", s.page(files))
	s.mux.HandleFunc("GET /", s.allow(access.Watch, func(w http.ResponseWriter, r *http.Request, _ access.User) { files.ServeHTTP(w, r) }))
	s.mux.HandleFunc("GET /ws", s.allow(access.Watch, s.serveSocket))
	s.mux.HandleFunc("GET /api/me", s.allow(access.Watch, func(w http.ResponseWriter, _ *http.Request, user access.User) {
		settings := s.gate.Store().Settings()
		reply(w, map[string]any{
			"name": user.Name, "role": user.Role, "station": settings.Station, "color": settings.Color, "demo": s.gate.Demo(),
		})
	}))

	// For managers.
	s.mux.HandleFunc("GET /api/manage", s.allow(access.Manage, func(w http.ResponseWriter, _ *http.Request, _ access.User) {
		reply(w, s.gate.Store().Data())
	}))
	s.mux.HandleFunc("PUT /api/manage/settings", s.allow(access.Manage, func(w http.ResponseWriter, r *http.Request, _ access.User) {
		var n access.Settings
		if !read(w, r, &n) {
			return
		}
		if s.gate.Demo() { // the demo must never contact a real console
			n.Console = s.gate.Store().Settings().Console
		}
		s.answer(w, s.gate.Store().SetSettings(n))
	}))
	s.mux.HandleFunc("PUT /api/manage/users/{id}", s.allow(access.Manage, func(w http.ResponseWriter, r *http.Request, _ access.User) {
		var n struct {
			Role    access.Role `json:"role"`
			Blocked bool        `json:"blocked"`
		}
		if !read(w, r, &n) {
			return
		}
		s.answer(w, s.gate.Store().SetUser(r.PathValue("id"), n.Role, n.Blocked))
	}))
}

// ServeHTTP checks the address and the origin before anything else.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.gate.OwnHost(r.Host) {
		http.Error(w, "Open this page at "+s.gate.Address(), http.StatusMisdirectedRequest)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-cache") // a new version must show at once
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	// Another site must not show the page in a frame: a click there would operate the console.
	h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' ws://"+r.Host+" wss://"+r.Host+
		"; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	s.checked.ServeHTTP(w, r)
}

// allow lets only users with at least this role through.
func (s *Server) allow(role access.Role, next forUser) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.gate.Check(s.gate.Token(r))
		switch {
		case !ok:
			http.Error(w, "not logged in", http.StatusUnauthorized)
		case role == access.Manage && user.Role != access.Manage:
			http.Error(w, "only for managers", http.StatusForbidden)
		default:
			next(w, r, user)
		}
	}
}

// page serves the page, or sends the browser to the login.
func (s *Server) page(files http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.gate.Check(s.gate.Token(r)); !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		files.ServeHTTP(w, r)
	}
}

func (s *Server) serveLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.gate.Check(s.gate.Token(r)); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	settings := s.gate.Store().Settings()
	if err := loginPage.Execute(w, map[string]string{"Station": settings.Station, "Color": settings.Color, "Problem": r.URL.Query().Get("problem")}); err != nil {
		s.log.Warn("login page not sent", "error", err)
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v) // the browser may be gone
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, "invalid", http.StatusBadRequest)
		return false
	}
	return true
}

// answer tells how a change went. The page has a sentence for each status.
func (s *Server) answer(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		reply(w, s.gate.Store().Data())
	case errors.Is(err, access.ErrInvalid):
		http.Error(w, "invalid", http.StatusBadRequest)
	case errors.Is(err, access.ErrUnknown):
		http.Error(w, "unknown user", http.StatusNotFound)
	case errors.Is(err, access.ErrFixed):
		http.Error(w, "fixed", http.StatusConflict)
	default:
		s.log.Error("change not saved", "error", err)
		http.Error(w, "not saved", http.StatusInternalServerError)
	}
}
