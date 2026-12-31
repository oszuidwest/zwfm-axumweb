// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
)

const maxBody = 4096

// The login and the management page are filled in here, from what the program knows at
// that moment. The console page is a plain file: all it shows comes over /ws.
var pages = template.Must(template.ParseFS(embedded, "pages/*.html"))

func (s *Server) routes() *http.ServeMux {
	static, err := fs.Sub(embedded, "static")
	if err != nil {
		panic(err) // only possible with an invalid path above
	}
	files := http.FileServerFS(static)
	mux := http.NewServeMux()

	// Without a login. These files say nothing about the console.
	for _, name := range []string{"/css/app.css", "/js/objects.js", "/js/texts.js", "/js/page.js"} {
		mux.Handle("GET "+name, files)
	}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.gate.Check(s.gate.Token(r)); ok {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		settings := s.gate.Store().Settings()
		s.show(w, "login.html", map[string]string{"Station": settings.Station, "Color": settings.Color, "Problem": r.URL.Query().Get("problem")})
	})
	if !s.gate.Demo() {
		mux.HandleFunc("GET /login/start", s.gate.Start)
		mux.HandleFunc("GET /login/callback", func(w http.ResponseWriter, r *http.Request) {
			to := "/"
			if problem := s.gate.Finish(w, r); problem != "" {
				to = "/login?problem=" + problem
			}
			http.Redirect(w, r, to, http.StatusSeeOther) //nolint:gosec // with one of the codes of Finish
		})
		mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
			s.gate.Logout(w, r)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		})
	}

	// For everybody who is logged in. /ws tells a stranger so itself, in a way the page understands.
	mux.HandleFunc("GET /ws", s.serveSocket)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		switch _, ok := s.gate.Check(s.gate.Token(r)); {
		case ok:
			files.ServeHTTP(w, r)
		case r.URL.Path == "/":
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		default:
			http.Error(w, "not logged in", http.StatusUnauthorized)
		}
	})

	// For managers. A change holds one value and its address says which, so it cannot
	// touch what the manager did not mean.
	mux.HandleFunc("GET /manage", func(w http.ResponseWriter, r *http.Request) {
		if user, ok := s.gate.Check(s.gate.Token(r)); !ok || user.Role != access.Manage {
			http.Redirect(w, r, "/", http.StatusSeeOther) // which sends a stranger on to the login
			return
		}
		s.show(w, "manage.html", map[string]any{
			"Data": s.gate.Store().Data(), "Roles": access.Roles, "Demo": s.gate.Demo(), "Problem": r.URL.Query().Get("problem"),
		})
	})
	mux.HandleFunc("POST /manage/settings/{name}", s.change(func(r *http.Request, by, value string) error {
		return s.gate.Store().SetSetting(by, r.PathValue("name"), value)
	}))
	mux.HandleFunc("POST /manage/people/{id}/role", s.change(func(r *http.Request, by, value string) error {
		return s.gate.Store().SetRole(by, r.PathValue("id"), access.Role(value))
	}))
	mux.HandleFunc("POST /manage/people/{id}/blocked", s.change(func(r *http.Request, by, value string) error {
		return s.gate.Store().SetBlocked(by, r.PathValue("id"), value == "true")
	}))
	return mux
}

// ServeHTTP sets what holds for every answer.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store") // a new version shows at once, and Back shows nothing after logging out
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	// Another site must not show the page in a frame: a click there would operate the console.
	h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' ws://"+r.Host+" wss://"+r.Host+
		"; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	s.handler.ServeHTTP(w, r)
}

func (s *Server) show(w http.ResponseWriter, page string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ExecuteTemplate(w, page, data); err != nil {
		s.log.Warn("page not sent", "page", page, "error", err)
	}
}

// change handles one change of a manager and sends the browser back to the management
// page, to the place of the change. The store decides whether by may change anything.
func (s *Server) change(apply func(r *http.Request, by, value string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _ := s.gate.Check(s.gate.Token(r))
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		err := access.ErrInvalid
		if r.ParseForm() == nil && r.PostForm.Has("value") {
			err = apply(r, user.ID, r.PostForm.Get("value"))
		}
		to := "/manage?problem=failed"
		switch {
		case err == nil:
			to = (&url.URL{Path: "/manage", Fragment: strings.TrimPrefix(r.URL.Path, "/manage/")}).String()
		case errors.Is(err, access.ErrForbidden):
			to = "/" // which sends a stranger on to the login
		case errors.Is(err, access.ErrInvalid):
			to = "/manage?problem=invalid"
		default:
			s.log.Error("change not saved", "error", err)
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}
