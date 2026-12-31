// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"strings"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
)

const maxBody = 4096

var errNoManager = errors.New("only for managers")

var loginPage = template.Must(template.ParseFS(static, "static/login.html"))

func (s *Server) routes() *http.ServeMux {
	page, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // only possible with an invalid path above
	}
	files := http.FileServerFS(page)
	mux := http.NewServeMux()

	// Without a login. These files say nothing about the console.
	for _, name := range []string{"/css/app.css", "/js/objects.js", "/js/texts.js", "/js/login.js"} {
		mux.Handle("GET "+name, files)
	}
	mux.HandleFunc("GET /login", s.serveLogin)
	if !s.gate.Demo() {
		mux.HandleFunc("GET /login/start", s.gate.Start)
		mux.HandleFunc("GET /login/callback", func(w http.ResponseWriter, r *http.Request) {
			to := "/"
			if problem := s.gate.Finish(w, r); problem != "" {
				to = "/login?problem=" + problem
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
		})
		mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
			s.gate.Logout(w, r)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		})
	}

	// For everybody who is logged in.
	mux.HandleFunc("GET /", s.allow(access.Watch, files.ServeHTTP))
	mux.HandleFunc("GET /ws", s.allow(access.Watch, s.serveSocket))
	mux.HandleFunc("GET /api/me", s.allow(access.Watch, func(w http.ResponseWriter, r *http.Request) {
		user, _ := s.gate.Check(s.gate.Token(r))
		settings := s.gate.Store().Settings()
		reply(w, map[string]any{
			"name": user.Name, "role": user.Role, "station": settings.Station, "color": settings.Color, "demo": s.gate.Demo(),
		})
	}))

	// For managers.
	mux.HandleFunc("GET /api/manage", s.allow(access.Manage, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, s.gate.Store().Data())
	}))
	mux.HandleFunc("PATCH /api/manage/settings", s.allow(access.Manage, func(w http.ResponseWriter, r *http.Request) {
		var n struct{ Console, Station, Color *string }
		s.change(w, r, &n, func() error {
			if s.gate.Demo() { // the demo must never contact a real console
				n.Console = nil
			}
			return s.gate.Store().SetSettings(n.Console, n.Station, n.Color)
		})
	}))
	mux.HandleFunc("PATCH /api/manage/users/{id}", s.allow(access.Manage, func(w http.ResponseWriter, r *http.Request) {
		var n struct {
			Role    access.Role `json:"role"`
			Blocked *bool       `json:"blocked"`
		}
		s.change(w, r, &n, func() error { return s.gate.Store().SetUser(r.PathValue("id"), n.Role, n.Blocked) })
	}))
	return mux
}

// ServeHTTP checks the address and the origin before anything else.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.gate.OwnHost(r.Host) {
		http.Error(w, "Open this page at "+s.gate.Address(), http.StatusMisdirectedRequest)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store") // a new version shows at once, and Back shows nothing after logging out
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	// Another site must not show the page in a frame: a click there would operate the console.
	h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' ws://"+r.Host+" wss://"+r.Host+
		"; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	s.handler.ServeHTTP(w, r)
}

// allow lets only users with at least this role through. A page sends others to the login.
func (s *Server) allow(role access.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.gate.Check(s.gate.Token(r))
		switch {
		case !ok && (r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html")):
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		case !ok:
			http.Error(w, "not logged in", http.StatusUnauthorized)
		case role == access.Manage && user.Role != access.Manage:
			http.Error(w, errNoManager.Error(), http.StatusForbidden)
		default:
			next(w, r)
		}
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
	_ = json.NewEncoder(w).Encode(v) // the browser may be gone
}

// change reads what a manager changes into v, applies it and tells how it went. The page has
// a sentence for each status. A manager who just lost the role must not be able to undo
// that with a request that was under way, so the rights are checked again, one change at a time.
func (s *Server) change(w http.ResponseWriter, r *http.Request, v any, apply func() error) {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, "invalid", http.StatusBadRequest)
		return
	}
	s.changing.Lock()
	err := errNoManager
	if user, ok := s.gate.Check(s.gate.Token(r)); ok && user.Role == access.Manage {
		err = apply()
	}
	s.changing.Unlock() // before the answer, because sending that can take long
	switch {
	case errors.Is(err, errNoManager):
		http.Error(w, err.Error(), http.StatusForbidden)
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
