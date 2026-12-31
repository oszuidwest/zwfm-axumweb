// SPDX-License-Identifier: GPL-2.0-only

package access

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
)

var (
	boss   = entra.Person{ID: "id-boss", Name: "Boss", Account: "boss@example.org"}
	viewer = entra.Person{ID: "id-viewer", Name: "Viewer", Account: "viewer@example.org"}
)

type site struct {
	*Gate
	login *entra.Entra
	url   string
	file  string
}

// open starts a page with only a login. "/" says who is logged in.
func open(t *testing.T) *site {
	t.Helper()
	s := &site{login: entra.Start(), file: filepath.Join(t.TempDir(), "data.json")}
	t.Cleanup(s.login.Close)
	mux := http.NewServeMux()
	h := httptest.NewServer(mux)
	t.Cleanup(h.Close)
	s.url = h.URL
	store, err := Open(s.file, boss.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Gate = New(Config{
		Tenant: entra.Tenant, ClientID: entra.ClientID, ClientSecret: entra.ClientSecret, Authority: s.login.URL,
	}, store, slog.New(slog.DiscardHandler))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if user, ok := s.Check(s.Token(r)); ok {
			_, _ = w.Write([]byte(user.Name + " " + string(user.Role)))
		}
	})
	mux.HandleFunc("GET /login/start", s.Start)
	mux.HandleFunc("GET /login/callback", func(w http.ResponseWriter, r *http.Request) {
		if problem := s.Finish(w, r); problem != "" {
			_, _ = w.Write([]byte("problem " + problem))
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("POST /logout", s.Logout)
	return s
}

func browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

func get(t *testing.T, c *http.Client, address string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func (s *site) enter(t *testing.T, p entra.Person) (c *http.Client, page string) {
	t.Helper()
	s.login.Next(p)
	c = browser(t)
	return c, get(t, c, s.url+"/login/start")
}

// set changes a value as the first manager.
func (s *site) set(t *testing.T, name, value string) {
	t.Helper()
	if err := s.store.Set(boss.ID, name, value); err != nil {
		t.Fatalf("%s to %q: %v", name, value, err)
	}
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func TestLoginRolesAndHistory(t *testing.T) {
	t.Parallel()
	s := open(t)
	_, page := s.enter(t, boss)
	want(t, "first manager", page, "Boss manage")
	c, page := s.enter(t, viewer)
	want(t, "somebody new", page, "Viewer watch")

	s.set(t, "people/id-viewer/role", "operate")
	want(t, "new role, same session", get(t, c, s.url), "Viewer operate")
	s.set(t, "people/id-viewer/blocked", "true")
	want(t, "blocked, same session", get(t, c, s.url), "")
	_, page = s.enter(t, viewer)
	want(t, "blocked, new login", page, "problem blocked")

	// Everything is in the file, and only its owner can read it.
	again, err := Open(s.file, boss.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := again.Data()
	if len(d.Users) != 2 || !d.Users[0].Fixed || d.Users[1].Role != Operate || !d.Users[1].Blocked {
		t.Errorf("users in the file: %+v", d.Users)
	}
	if len(d.Logins) != 2 || d.Logins[0].Email != viewer.Account || d.Logins[1].Email != boss.Account {
		t.Errorf("history in the file: %+v", d.Logins)
	}
	if info, err := os.Stat(s.file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("file: %v, %v", info, err)
	}
}

// Another first manager in the settings of the program: the old one gets back their own role.
func TestFirstManagerChanges(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.enter(t, boss)
	s.enter(t, viewer)
	s.set(t, "people/id-viewer/blocked", "true")
	other, err := Open(s.file, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]Role{viewer.ID: Manage, boss.ID: Watch} {
		if u, ok := other.user(id); !ok || u.Role != want {
			t.Errorf("%s is %+v, want the role %s", id, u, want)
		}
	}
	if err := other.Set(viewer.ID, "people/id-boss/role", "operate"); err != nil {
		t.Errorf("former first manager cannot be changed: %v", err)
	}

	// Somebody else who gets the account name of the first manager is not that person.
	if err := other.login("id-new", "New", viewer.Account, time.Now()); err != nil {
		t.Fatal(err)
	}
	if u, _ := other.user("id-new"); u.Role != Watch {
		t.Errorf("the account name alone gave %+v", u)
	}
}

func TestLogoutAndExpiry(t *testing.T) {
	t.Parallel()
	s := open(t)
	c, _ := s.enter(t, viewer)
	res, err := c.Post(s.url+"/logout", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	want(t, "after logging out", get(t, c, s.url), "")
	if n := len(s.sessions); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	s.login.Next(boss)
	want(t, "before somebody else", get(t, c, s.url+"/login/start"), "Boss manage")
	s.login.Next(viewer)
	want(t, "somebody else in the same browser", get(t, c, s.url+"/login/start"), "Viewer watch")
	if n := len(s.sessions); n != 1 {
		t.Errorf("%d sessions after two people in one browser", n)
	}

	age := func(d time.Duration) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, x := range s.sessions {
			x.begun, x.used = x.begun.Add(-d), x.used.Add(-d)
		}
	}
	age(sessionIdle - time.Hour)
	want(t, "just in time", get(t, c, s.url), "Viewer watch")
	age(sessionIdle - time.Hour)
	want(t, "kept alive by use", get(t, c, s.url), "Viewer watch")
	age(sessionIdle + time.Hour)
	want(t, "not used for too long", get(t, c, s.url), "")

	c, _ = s.enter(t, viewer)
	s.mu.Lock()
	for _, x := range s.sessions {
		x.begun = x.begun.Add(-sessionMax)
	}
	s.mu.Unlock()
	want(t, "used for longer than the maximum", get(t, c, s.url), "")

	_, page := s.enter(t, entra.Person{ID: "id-desk", Account: "desk@example.org"})
	want(t, "account without a name", page, "desk@example.org watch")
}

func TestLoginIsRefused(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(map[string]any){
		"another issuer":     func(c map[string]any) { c["iss"] = "https://login.example.org/v2.0" },
		"another program":    func(c map[string]any) { c["aud"] = "other" },
		"expired":            func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"without expiry":     func(c map[string]any) { delete(c, "exp") },
		"another login":      func(c map[string]any) { c["nonce"] = "other" },
		"without a nonce":    func(c map[string]any) { delete(c, "nonce") },
		"without an ID":      func(c map[string]any) { delete(c, "oid") },
		"without an account": func(c map[string]any) { delete(c, "preferred_username") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			s.login.Change(spoil)
			c, page := s.enter(t, viewer)
			want(t, "answer", page, "problem failed")
			want(t, "page", get(t, c, s.url), "")
			if d := s.store.Data(); len(d.Users)+len(d.Logins) != 0 {
				t.Errorf("kept %+v", d)
			}
		})
	}
}

// Somebody can send a link with their own code, to let another person work in their name.
func TestCallbackNeedsTheSameBrowser(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.login.Next(viewer)
	attacker := browser(t)
	var link, state string
	attacker.CheckRedirect = func(r *http.Request, _ []*http.Request) error {
		if r.URL.Path == "/login/callback" {
			link, state = r.URL.String(), r.URL.Query().Get("state")
			return http.ErrUseLastResponse
		}
		return nil
	}
	get(t, attacker, s.url+"/login/start")
	if link == "" {
		t.Fatal("no way back")
	}
	victim := browser(t)
	want(t, "without a login under way", get(t, victim, link), "problem expired")
	victim.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get(t, victim, s.url+"/login/start")
	want(t, "during another login", get(t, victim, link), "problem expired")
	want(t, "cancelled at Microsoft", get(t, attacker, s.url+"/login/callback?error=access_denied&state="+state), "problem denied")
}

// The address of the page is the one that the browser asked for. Only a browser on this
// computer itself comes without https.
func TestAddressOfThePage(t *testing.T) {
	t.Parallel()
	g := New(Config{Tenant: entra.Tenant}, &Store{}, slog.New(slog.DiscardHandler))
	for host, local := range map[string]bool{
		"axum.example.org": false, "axum.example.org:8443": false, "192.0.2.7:8094": false, "localhost.example.org": false,
		"localhost": true, "localhost:8094": true, "127.0.0.1:8094": true, "[::1]:8094": true,
	} {
		back, prefix := "https://"+host+"/login/callback", "__Host-"
		if local {
			back, prefix = "http://"+host+"/login/callback", ""
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login/start", http.NoBody)
		r.Host = host
		w, second := httptest.NewRecorder(), httptest.NewRecorder()
		g.Start(w, r)
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil || to.Scheme+"://"+to.Host != authority || to.Query().Get("redirect_uri") != back {
			t.Errorf("%s: sent to %v, %v", host, to, err)
		}
		g.begin(second, r, "id")
		cookies := slices.Concat(w.Result().Cookies(), second.Result().Cookies())
		if len(cookies) != 2 {
			t.Fatalf("%s: %d cookies", host, len(cookies))
		}
		for _, c := range cookies {
			if c.Secure == local || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || !strings.HasPrefix(c.Name, prefix+"axumweb-") {
				t.Errorf("%s: cookie %v", host, c)
			}
		}
	}
}

// A manager changes one value at a time, and only a value that can be right.
func TestSet(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.enter(t, boss)
	s.enter(t, viewer)
	for _, bad := range [][2]string{
		{"settings/console", "http://192.0.2.1"}, {"settings/console", "192.0.2.1/x"}, {"settings/console", "a b"},
		{"settings/console", "192.0.2.1:65536"}, {"settings/console", "192.0.2.1:"}, {"settings/console", ":34848"},
		{"settings/color", "red"}, {"settings/color", "#12345"}, {"settings/color", "#1F56C8"}, {"settings/color", ""},
		{"settings/station", strings.Repeat("x", 41)}, {"settings/users", "x"}, {"settings", "x"}, {"", "x"},
		{"people/id-viewer/role", "owner"}, {"people/id-viewer/blocked", "yes"}, {"people/id-viewer/name", "x"},
		{"people/id-nobody/role", "watch"}, {"people/id-boss/role", "watch"}, {"people/id-boss/blocked", "true"},
	} {
		if err := s.store.Set(boss.ID, bad[0], bad[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if d := s.store.Data(); d.Settings != (Settings{}) || d.Users[1].Role != Watch || d.Users[1].Blocked {
		t.Errorf("a refused value changed something: %+v", d)
	}
	s.set(t, "settings/console", "192.0.2.1:65535")
	s.set(t, "settings/console", "axum.example.org")
	s.set(t, "settings/console", "")
	s.set(t, "settings/console", " 192.0.2.1 ")
	s.set(t, "settings/color", "#1f56c8")
	s.set(t, "settings/station", "Radio Één")
	s.set(t, "people/id-viewer/blocked", "true")
	s.set(t, "people/id-viewer/role", "manage")
	again, err := Open(s.file, boss.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d := again.Data(); d.Settings != (Settings{"192.0.2.1", "Radio Één", "#1f56c8"}) || d.Users[1].Role != Manage || !d.Users[1].Blocked {
		t.Errorf("in the file: %+v", d)
	}

	// What cannot be saved does not change either.
	if err := os.RemoveAll(filepath.Dir(s.file)); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Set(boss.ID, "settings/station", "Lost"); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("without a folder: %v", err)
	}
	want(t, "station", s.store.Settings().Station, "Radio Één")
	if _, err := Open(s.file, boss.ID); err == nil {
		t.Error("starts without a folder")
	}
}

// Whoever changes something must be a manager at that very moment.
func TestOnlyAManagerChanges(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.enter(t, boss)
	s.enter(t, viewer)
	const role = "people/id-viewer/role"
	refused := func(who, by string) {
		t.Helper()
		for name, value := range map[string]string{"settings/station": "Mine", role: "manage", "people/id-viewer/blocked": "false", "nonsense": ""} {
			if err := s.store.Set(by, name, value); !errors.Is(err, ErrForbidden) {
				t.Errorf("%s, %s: %v", who, name, err)
			}
		}
	}
	refused("a viewer", viewer.ID)
	refused("a stranger", "id-nobody")
	refused("nobody", "")
	s.set(t, role, "manage")
	if err := s.store.Set(viewer.ID, "settings/station", "Radio"); err != nil {
		t.Errorf("a new manager: %v", err)
	}
	s.set(t, "people/id-viewer/blocked", "true")
	refused("a blocked manager", viewer.ID)
	s.set(t, "people/id-viewer/blocked", "false")

	// Somebody who keeps asking for the role while it is taken away does not get it back.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				_ = s.store.Set(viewer.ID, role, "manage")
			}
		})
	}
	s.set(t, role, "watch")
	wg.Wait()
	refused("a former manager", viewer.ID)
	want(t, "station", s.store.Settings().Station, "Radio")
}
