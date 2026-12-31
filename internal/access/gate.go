// SPDX-License-Identifier: GPL-2.0-only

package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	authority     = "https://login.microsoftonline.com"
	loginTime     = 10 * time.Minute    // to finish the login at Microsoft
	sessionIdle   = 24 * time.Hour      // without an open page
	sessionMax    = 30 * 24 * time.Hour // then everybody logs in again
	clockSkew     = time.Minute
	exchangeLimit = 20 * time.Second
	maxAnswer     = 1 << 20
)

// Config says how people log in.
type Config struct {
	URL          *url.URL // the address of the page, without a path
	Tenant       string   // of the organization at Microsoft
	ClientID     string
	ClientSecret string

	Authority string // empty for login.microsoftonline.com; the lab has its own
}

type session struct {
	user           string // id
	begun, expires time.Time
}

// Gate lets people in. Sessions are only in memory: a restart logs everybody out.
type Gate struct {
	cfg   Config
	store *Store
	log   *slog.Logger
	demo  bool

	mu       sync.Mutex
	sessions map[string]*session
}

// New returns a gate that lets people of one tenant in.
func New(cfg Config, store *Store, log *slog.Logger) *Gate {
	if cfg.Authority == "" {
		cfg.Authority = authority
	}
	return &Gate{cfg: cfg, store: store, log: log, sessions: map[string]*session{}}
}

// NewDemo returns a gate without a login, for a simulated console at this address.
// Everybody is a manager, and the other people are invented.
func NewDemo(console string) *Gate {
	now := time.Now()
	return &Gate{demo: true, store: &Store{moved: make(chan struct{}, 1), data: Data{
		Settings: Settings{Console: console, Station: "Radio Example"},
		Users: []User{
			{ID: "1", Name: "Robin Example", Email: "robin@example.org", Role: Manage, Fixed: true, LastLogin: now.Add(-20 * time.Minute)},
			{ID: "2", Name: "Sam Example", Email: "sam@example.org", Role: Operate, LastLogin: now.Add(-3 * time.Hour)},
			{ID: "3", Name: "Alex Example", Email: "alex@example.org", Role: Watch, LastLogin: now.Add(-50 * time.Hour)},
		},
		Logins: []Login{
			{now.Add(-20 * time.Minute), "Robin Example", "robin@example.org"},
			{now.Add(-3 * time.Hour), "Sam Example", "sam@example.org"},
			{now.Add(-50 * time.Hour), "Alex Example", "alex@example.org"},
		},
	}}}
}

// Demo reports whether there is no login.
func (g *Gate) Demo() bool { return g.demo }

// Store returns the users and settings.
func (g *Gate) Store() *Store { return g.store }

// Address returns the address of the page, or nothing for the demo.
func (g *Gate) Address() string {
	if g.demo {
		return ""
	}
	return g.cfg.URL.String()
}

// OwnHost reports whether a request is for the address of the page. Another name can
// belong to a web site that tries to read the console through a browser.
func (g *Gate) OwnHost(host string) bool {
	return g.demo || strings.EqualFold(host, g.cfg.URL.Host)
}

func (g *Gate) secure() bool { return g.cfg.URL.Scheme == "https" }

// cookie returns the full name of a cookie. The prefix stops other sites of the same
// domain from setting it.
func (g *Gate) cookie(name string) string {
	if g.secure() {
		return "__Host-axumweb-" + name
	}
	return "axumweb-" + name
}

func (g *Gate) setCookie(w http.ResponseWriter, name, value string, age time.Duration) {
	c := &http.Cookie{ //nolint:gosec // Secure is only off for http://localhost
		Name: g.cookie(name), Value: value, Path: "/", MaxAge: int(age.Seconds()),
		HttpOnly: true, Secure: g.secure(), SameSite: http.SameSiteLaxMode, // Strict would lose it on the way back from Microsoft
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// Token returns the session of a request, for Check.
func (g *Gate) Token(r *http.Request) string {
	if g.demo {
		return ""
	}
	c, err := r.Cookie(g.cookie("session"))
	if err != nil {
		return ""
	}
	return c.Value
}

// Check returns the user of a session as they are now, and keeps the session alive.
func (g *Gate) Check(token string) (User, bool) {
	if g.demo {
		return User{ID: "demo", Name: "Demo", Email: "demo", Role: Manage}, true
	}
	now := time.Now()
	g.mu.Lock()
	s := g.sessions[token]
	if s == nil || now.After(s.expires) {
		delete(g.sessions, token)
		g.mu.Unlock()
		return User{}, false
	}
	s.expires = now.Add(sessionIdle)
	if last := s.begun.Add(sessionMax); s.expires.After(last) {
		s.expires = last
	}
	id := s.user
	g.mu.Unlock()
	return g.store.user(id)
}

func (g *Gate) begin(w http.ResponseWriter, user string) {
	now, token := time.Now(), rand.Text()
	g.mu.Lock()
	maps.DeleteFunc(g.sessions, func(_ string, s *session) bool { return now.After(s.expires) })
	g.sessions[token] = &session{user: user, begun: now, expires: now.Add(sessionIdle)}
	g.mu.Unlock()
	g.setCookie(w, "session", token, sessionMax)
}

// Logout ends the session of a request.
func (g *Gate) Logout(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	delete(g.sessions, g.Token(r))
	g.mu.Unlock()
	g.setCookie(w, "session", "", 0)
}

func (g *Gate) redirectURI() string { return g.cfg.URL.String() + "/login/callback" }

// attempt is one login under way. It is in a cookie, so only the browser that began can finish.
type attempt struct{ state, nonce, verifier string }

// Start sends the browser to Microsoft.
func (g *Gate) Start(w http.ResponseWriter, r *http.Request) {
	a := attempt{rand.Text(), rand.Text(), rand.Text() + rand.Text()}
	g.setCookie(w, "login", a.state+"."+a.nonce+"."+a.verifier, loginTime)
	challenge := sha256.Sum256([]byte(a.verifier))
	http.Redirect(w, r, g.endpoint("authorize")+"?"+url.Values{
		"client_id":             {g.cfg.ClientID},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"redirect_uri":          {g.redirectURI()},
		"scope":                 {"openid profile"},
		"prompt":                {"select_account"}, // a computer in a studio is shared
		"state":                 {a.state},
		"nonce":                 {a.nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}.Encode(), http.StatusSeeOther)
}

func (g *Gate) endpoint(name string) string {
	return g.cfg.Authority + "/" + g.cfg.Tenant + "/oauth2/v2.0/" + name
}

func same(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Finish handles the way back from Microsoft. It returns a code for the login page, or
// nothing when the session has begun.
func (g *Gate) Finish(w http.ResponseWriter, r *http.Request) (problem string) {
	c, err := r.Cookie(g.cookie("login"))
	g.setCookie(w, "login", "", 0)
	if err != nil {
		return "expired"
	}
	parts := strings.Split(c.Value, ".")
	q := r.URL.Query()
	if len(parts) != 3 || !same(parts[0], q.Get("state")) {
		return "expired"
	}
	a := attempt{parts[0], parts[1], parts[2]}
	switch reason := q.Get("error"); {
	case reason == "access_denied":
		return "denied"
	case reason != "":
		g.log.Error("Microsoft refused the login", "error", short(reason), "description", short(q.Get("error_description")))
		return "failed"
	}
	who, err := g.exchange(r.Context(), q.Get("code"), a)
	if err != nil {
		g.log.Error("login failed", "error", err)
		return "failed"
	}
	if err := g.store.login(who.ID, who.Name, who.Account, time.Now()); err != nil {
		g.log.Warn("login refused", "user", who.Account, "error", err)
		if errors.Is(err, ErrBlocked) {
			return "blocked"
		}
		return "failed"
	}
	g.log.Info("logged in", "user", who.Account)
	g.begin(w, who.ID)
	return ""
}

// short limits text from outside in the log.
func short(s string) string { return fmt.Sprintf("%.300q", s) }

// claims is what the ID token says.
type claims struct {
	Issuer   string  `json:"iss"`
	Audience string  `json:"aud"`
	Expires  float64 `json:"exp"`
	Nonce    string  `json:"nonce"`
	ID       string  `json:"oid"`
	Name     string  `json:"name"`
	Account  string  `json:"preferred_username"`
}

// exchange trades the code for an ID token and checks what it says. The token comes
// straight from Microsoft over TLS, which proves its origin in place of the signature
// (OpenID Connect Core 3.1.3.7, point 6).
func (g *Gate) exchange(ctx context.Context, code string, a attempt) (*claims, error) {
	ctx, cancel := context.WithTimeout(ctx, exchangeLimit)
	defer cancel()
	form := url.Values{
		"client_id": {g.cfg.ClientID}, "client_secret": {g.cfg.ClientSecret},
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {g.redirectURI()}, "code_verifier": {a.verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint("token"), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	var answer struct {
		IDToken     string `json:"id_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&answer); err != nil {
		return nil, fmt.Errorf("answer from Microsoft with status %d: %w", res.StatusCode, err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("answer from Microsoft with status %d: %s: %s", res.StatusCode, short(answer.Error), short(answer.Description))
	}
	return g.read(answer.IDToken, a.nonce)
}

func (g *Gate) read(token, nonce string) (*claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("no ID token from Microsoft")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("ID token: %w", err)
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("ID token: %w", err)
	}
	switch {
	case c.Issuer != g.cfg.Authority+"/"+g.cfg.Tenant+"/v2.0":
		return nil, fmt.Errorf("ID token is from %s", short(c.Issuer))
	case c.Audience != g.cfg.ClientID:
		return nil, fmt.Errorf("ID token is for %s", short(c.Audience))
	case time.Now().After(time.Unix(int64(c.Expires), 0).Add(clockSkew)):
		return nil, errors.New("ID token has expired; is the clock of this computer right?")
	case !same(c.Nonce, nonce):
		return nil, errors.New("ID token belongs to another login")
	case c.ID == "" || c.Account == "":
		return nil, errors.New("ID token does not say who it is")
	}
	return &c, nil
}
