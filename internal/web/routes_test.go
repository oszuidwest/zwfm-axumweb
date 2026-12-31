// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
)

var (
	boss = entra.Person{ID: "id-boss", Name: "Boss", Account: "boss@example.org"}
	sam  = entra.Person{ID: "id-sam", Name: "Sam", Account: "sam@example.org"}
)

// station is a page with the login of the lab.
type station struct {
	*env
	page  string
	login *entra.Entra
}

func open(t *testing.T) *station {
	t.Helper()
	login := entra.Start()
	t.Cleanup(login.Close)
	h := httptest.NewUnstartedServer(nil)
	address := &url.URL{Scheme: "http", Host: h.Listener.Addr().String()}
	store, err := access.Open(filepath.Join(t.TempDir(), "data.json"), boss.ID)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	gate := access.New(access.Config{
		URL: address, Tenant: entra.Tenant, ClientID: entra.ClientID, ClientSecret: entra.ClientSecret, Authority: login.URL,
	}, store, log)
	surface := &fakeSurface{state: bridge.State{Rack: true}, subs: map[int]func(bridge.State, []bridge.Update){}}
	s := New(surface, gate, nil, log)
	h.Config.Handler = s
	h.Start()
	t.Cleanup(h.Close)
	t.Cleanup(s.Close)
	return &station{&env{Server: s, surface: surface, url: "ws://" + address.Host + "/ws"}, address.String(), login}
}

// person is a browser of somebody.
type person struct {
	*http.Client
	t    *testing.T
	page string
}

func (s *station) enter(t *testing.T, p entra.Person) *person {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &person{&http.Client{Jar: jar}, t, s.page}
	if p.ID != "" {
		s.login.Next(p)
		if status, body := c.do("GET", "/login/start", ""); status != 200 || !strings.Contains(body, `id="panels"`) {
			t.Fatalf("login gave status %d", status)
		}
	}
	return c
}

func (c *person) do(method, path, body string, header ...string) (status int, answer string) {
	c.t.Helper()
	r, err := http.NewRequestWithContext(c.t.Context(), method, c.page+path, strings.NewReader(body))
	if err != nil {
		c.t.Error(err) // not Fatal: also called outside the goroutine of the test
		return 0, ""
	}
	if len(header) == 2 {
		r.Header.Set(header[0], header[1])
	}
	res, err := c.Do(r)
	if err != nil {
		c.t.Error(err)
		return 0, ""
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Error(err)
	}
	return res.StatusCode, string(data)
}

func TestWhoSeesWhat(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger, manager, viewer := s.enter(t, entra.Person{}), s.enter(t, boss), s.enter(t, sam)
	tests := []struct {
		path                      string
		stranger, viewer, manager int
	}{
		{"/js/app.js", 401, 200, 200},
		{"/manage.html", 200, 200, 200}, // the login page for a stranger, and empty without the addresses below
		{"/ws", 401, 426, 426},          // 426: an ordinary request cannot become a WebSocket
		{"/api/me", 401, 200, 200},
		{"/api/manage", 401, 403, 200},
		{"/css/app.css", 200, 200, 200},
		{"/js/login.js", 200, 200, 200},
		{"/unknown", 401, 404, 404},
	}
	for _, tt := range tests {
		for who, want := range map[*person]int{stranger: tt.stranger, viewer: tt.viewer, manager: tt.manager} {
			if status, _ := who.do("GET", tt.path, ""); status != want {
				t.Errorf("%s: status %d, want %d", tt.path, status, want)
			}
		}
	}
	for _, path := range []string{"/", "/manage.html"} {
		if _, body := stranger.do("GET", path, ""); !strings.Contains(body, "/login/start") {
			t.Errorf("%s: a stranger does not get the login page", path)
		}
	}
	if _, body := stranger.do("GET", `/login?problem="><script>x`, ""); strings.Contains(body, "<script>x") {
		t.Error("text of the address is in the page as code")
	}
	if _, body := viewer.do("GET", "/api/me", ""); strings.TrimSpace(body) != `{"color":"","demo":false,"name":"Sam","role":"watch","station":""}` {
		t.Errorf("a viewer is told %s", body)
	}
}

func TestManage(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager, viewer := s.enter(t, boss), s.enter(t, sam)
	const operate = `{"role":"operate"}`
	tests := []struct {
		name, path, body string
		who              *person
		want             int
	}{
		{"role by a viewer", "/api/manage/users/id-sam", operate, viewer, 403},
		{"settings by a viewer", "/api/manage/settings", `{}`, viewer, 403},
		{"role", "/api/manage/users/id-sam", operate, manager, 200},
		{"unknown role", "/api/manage/users/id-sam", `{"role":"owner"}`, manager, 400},
		{"unknown user", "/api/manage/users/other", operate, manager, 404},
		{"first manager", "/api/manage/users/id-boss", operate, manager, 409},
		{"settings", "/api/manage/settings", `{"console":"192.0.2.1","station":"Radio","color":"#112233"}`, manager, 200},
		{"only the name", "/api/manage/settings", `{"station":"Radio Two"}`, manager, 200},
		{"block", "/api/manage/users/id-sam", `{"blocked":true}`, manager, 200},
		{"role of somebody blocked", "/api/manage/users/id-sam", `{"role":"manage"}`, manager, 200},
		{"wrong address", "/api/manage/settings", `{"console":"192.0.2.1 or so"}`, manager, 400},
		{"unknown setting", "/api/manage/settings", `{"users":[]}`, manager, 400},
		{"too much", "/api/manage/settings", strings.Repeat(" ", maxBody) + `{}`, manager, 400},
	}
	for _, tt := range tests {
		if status, body := tt.who.do("PATCH", tt.path, tt.body); status != tt.want {
			t.Errorf("%s: status %d (%s), want %d", tt.name, status, strings.TrimSpace(body), tt.want)
		}
	}
	if status, _ := manager.do("PATCH", "/api/manage/settings", `{}`, "Origin", "https://other.example"); status != 403 {
		t.Errorf("change from another site: status %d", status)
	}
	if got := s.gate.Store().Settings(); got != (access.Settings{Console: "192.0.2.1", Station: "Radio Two", Color: "#112233"}) {
		t.Errorf("settings %+v", got)
	}
	if u := s.gate.Store().Data().Users[1]; u.Role != access.Manage || !u.Blocked {
		t.Errorf("another role lifted the block: %+v", u)
	}
	if _, body := s.enter(t, entra.Person{}).do("GET", "/login", ""); !strings.Contains(body, "Radio") || !strings.Contains(body, "#112233") || strings.Contains(body, "192.0.2.1") {
		t.Error("login page must have the name and colour of the station, and not the address of the console")
	}
}

// A change of rights ends operating and releases a held button.
func TestRightsOfAnOpenPage(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.pingEvery = 50 * time.Millisecond
	viewer := s.enter(t, sam)
	b := s.connect(t, viewer.Client)
	b.mustAnswer("no-right", false)
	set := func(role access.Role, blocked bool) {
		t.Helper()
		if err := s.gate.Store().SetUser(sam.ID, role, &blocked); err != nil {
			t.Fatal(err)
		}
	}
	want := []operation{{1, 1040, 1}, {1, 1040, 0}}
	hold := func() {
		t.Helper()
		b.mustOperate()
		b.sensor(1, 1040, 1)
		s.eventually(t, time.Second, want[:len(want)-1])
	}

	set(access.Operate, false)
	hold()
	set(access.Watch, false)
	b.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "no-right" })
	s.eventually(t, time.Second, want)

	for name, end := range map[string]func(){
		"blocked":    func() { set(access.Operate, true) },
		"logged out": func() { viewer.do("POST", "/logout", "") },
	} {
		set(access.Operate, false)
		viewer = s.enter(t, sam)
		b = s.connect(t, viewer.Client)
		want = append(want, want[:2]...)
		hold()
		end()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		for {
			if _, _, err := b.conn.Read(ctx); err != nil {
				break
			}
		}
		if ctx.Err() != nil {
			t.Errorf("%s: still connected", name)
		}
		cancel()
		s.eventually(t, time.Second, want)
	}
}

// during runs when the program reads the body of a request.
type during func()

func (f during) Read([]byte) (int, error) { f(); return 0, io.EOF }

func TestRightsWhileTheRequestArrives(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager := s.enter(t, sam)
	set := func(role access.Role) {
		if err := s.gate.Store().SetUser(sam.ID, role, nil); err != nil {
			t.Error(err)
		}
	}
	for path, body := range map[string]string{"/api/manage/users/" + sam.ID: `{"role":"manage"}`, "/api/manage/settings": `{"station":"Late"}`} {
		set(access.Manage)
		demoted := during(func() { set(access.Watch) })
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, s.page+path, io.MultiReader(demoted, strings.NewReader(body)))
		for _, c := range manager.Jar.Cookies(r.URL) {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if d := s.gate.Store().Data(); w.Code != http.StatusForbidden || d.Users[0].Role != access.Watch || d.Settings.Station != "" {
			t.Errorf("%s: status %d, %+v", path, w.Code, d)
		}
	}
}

func TestLostRoleStaysLost(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager, other := s.enter(t, boss), s.enter(t, sam)
	role := "/api/manage/users/" + sam.ID
	manager.do("PATCH", role, `{"role":"manage"}`)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 { // keeps asking for the role
				other.do("PATCH", role, `{"role":"manage"}`)
			}
		})
	}
	manager.do("PATCH", role, `{"role":"watch"}`)
	wg.Wait()
	if status, _ := other.do("GET", "/api/manage", ""); status != http.StatusForbidden {
		t.Errorf("status %d after losing the role", status)
	}
}

func TestAddressOfThePage(t *testing.T) {
	t.Parallel()
	s := open(t)
	for _, path := range []string{"/", "/ws", "/login", "/css/app.css"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		r.Host = "other.example"
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusMisdirectedRequest || !strings.Contains(w.Body.String(), s.page) {
			t.Errorf("%s with another name: status %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login", nil)
	r.Host = strings.TrimPrefix(s.page, "http://")
	s.ServeHTTP(w, r)
	if policy := w.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Errorf("policy %q lets other sites show the page", policy)
	}
}
