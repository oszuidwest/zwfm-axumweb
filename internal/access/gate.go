// SPDX-License-Identifier: GPL-2.0-only

package access

import (
	"cmp"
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
	"net"
	"net/http"
	"net/netip"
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
	Tenant       string // of the organization at Microsoft
	ClientID     string
	ClientSecret string

	Authority string // empty for login.microsoftonline.com; the lab has its own
}

type session struct {
	user        string // id
	begun, used time.Time
}

func (s *session) over(now time.Time) bool {
	return now.Sub(s.used) > sessionIdle || now.Sub(s.begun) > sessionMax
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
	cfg.Authority = cmp.Or(cfg.Authority, authority)
	return &Gate{cfg: cfg, store: store, log: log, sessions: map[string]*session{}}
}

// demoID is the visitor of the demo.
const demoID = "demo"

// NewDemo returns a gate without a login. The visitor is the first manager, and the
// other people are invented.
func NewDemo() *Gate {
	now := time.Now()
	d := &Data{Settings: Settings{Station: "Radio Example"}, Users: []User{
		{ID: demoID, Name: "Demo", Email: "demo@example.org", LastLogin: now},
		{ID: "robin", Name: "Robin Example", Email: "robin@example.org", Role: Manage, LastLogin: now.Add(-20 * time.Minute)},
		{ID: "sam", Name: "Sam Example", Email: "sam@example.org", Role: Operate, LastLogin: now.Add(-3 * time.Hour)},
		{ID: "alex", Name: "Alex Example", Email: "alex@example.org", Role: Watch, LastLogin: now.Add(-50 * time.Hour)},
	}}
	for _, u := range d.Users {
		d.Logins = append(d.Logins, Login{u.LastLogin, u.Name, u.Email})
	}
	s := &Store{admin: demoID}
	s.data.Store(d)
	return &Gate{demo: true, store: s}
}

// Demo reports whether there is no login.
func (g *Gate) Demo() bool { return g.demo }

// Store returns the users and settings.
func (g *Gate) Store() *Store { return g.store }

// local reports whether the browser is on this computer and came without https. Every
// other browser comes through a proxy with https: Microsoft sends nobody back to
// another address without it.
func local(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return host == "localhost" || err == nil && ip.IsLoopback()
}

// cookie returns the full name of a cookie. The prefix stops other sites of the same
// domain from setting it.
func cookie(r *http.Request, name string) string {
	if local(r) {
		return "axumweb-" + name
	}
	return "__Host-axumweb-" + name
}

// setCookie sets a cookie, or removes it when age is negative. A browser sends it back
// only to the name under which it got it, so a page under another name has no session.
func setCookie(w http.ResponseWriter, r *http.Request, name, value string, age time.Duration) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is only off on this computer itself
		Name: cookie(r, name), Value: value, Path: "/", MaxAge: int(age.Seconds()),
		HttpOnly: true, Secure: !local(r), SameSite: http.SameSiteLaxMode, // Strict would lose it on the way back from Microsoft
	})
}

// Token returns the session of a request, for Check.
func (g *Gate) Token(r *http.Request) string {
	if g.demo {
		return ""
	}
	c, err := r.Cookie(cookie(r, "session"))
	if err != nil {
		return ""
	}
	return c.Value
}

// Check returns the user of a session as they are now, and keeps the session alive.
func (g *Gate) Check(token string) (User, bool) {
	if g.demo {
		return g.store.user(demoID)
	}
	now := time.Now()
	g.mu.Lock()
	s := g.sessions[token]
	if s == nil || s.over(now) {
		delete(g.sessions, token)
		g.mu.Unlock()
		return User{}, false
	}
	s.used = now
	id := s.user
	g.mu.Unlock()
	return g.store.user(id)
}

func (g *Gate) begin(w http.ResponseWriter, r *http.Request, user string) {
	now, token := time.Now(), rand.Text()
	g.mu.Lock()
	maps.DeleteFunc(g.sessions, func(_ string, s *session) bool { return s.over(now) })
	delete(g.sessions, g.Token(r)) // of whoever was logged in here before
	g.sessions[token] = &session{user: user, begun: now, used: now}
	g.mu.Unlock()
	setCookie(w, r, "session", token, sessionMax)
}

// Logout ends the session of a request.
func (g *Gate) Logout(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	delete(g.sessions, g.Token(r))
	g.mu.Unlock()
	setCookie(w, r, "session", "", -time.Second)
}

// redirectURI returns where Microsoft sends the browser back to: the name under which
// the browser reached this page. Microsoft only accepts an address that is registered
// with the application, so that list decides under which names people can log in.
func redirectURI(r *http.Request) string {
	if local(r) {
		return "http://" + r.Host + "/login/callback"
	}
	return "https://" + r.Host + "/login/callback"
}

// attempt is one login under way. It is in a cookie, so only the browser that began can finish.
type attempt struct{ state, nonce, verifier string }

// Start sends the browser to Microsoft.
func (g *Gate) Start(w http.ResponseWriter, r *http.Request) {
	a := attempt{rand.Text(), rand.Text(), rand.Text() + rand.Text()}
	setCookie(w, r, "login", a.state+"."+a.nonce+"."+a.verifier, loginTime)
	challenge := sha256.Sum256([]byte(a.verifier))
	http.Redirect(w, r, g.endpoint("authorize")+"?"+url.Values{
		"client_id":             {g.cfg.ClientID},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"redirect_uri":          {redirectURI(r)},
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
	c, err := r.Cookie(cookie(r, "login"))
	setCookie(w, r, "login", "", -time.Second)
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
	who, err := g.exchange(r, q.Get("code"), a)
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
	g.begin(w, r, who.ID)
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
func (g *Gate) exchange(r *http.Request, code string, a attempt) (*claims, error) {
	ctx, cancel := context.WithTimeout(r.Context(), exchangeLimit)
	defer cancel()
	form := url.Values{
		"client_id": {g.cfg.ClientID}, "client_secret": {g.cfg.ClientSecret},
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {redirectURI(r)}, "code_verifier": {a.verifier},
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
	c.Name = cmp.Or(c.Name, c.Account) // the name is optional
	return &c, nil
}
