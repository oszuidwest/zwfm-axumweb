// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"context"
	"errors"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/oszuidwest/zwfm-axumweb/internal/access"
	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
)

var (
	boss = entra.Person{ID: "id-boss", Name: "Boss", Account: "boss@example.org"}
	sam  = entra.Person{ID: "id-sam", Name: "Sam <b>", Account: "sam@example.org"}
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
	store, err := access.Open(filepath.Join(t.TempDir(), "data.json"), boss.ID)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	gate := access.New(access.Config{Tenant: entra.Tenant, ClientID: entra.ClientID, ClientSecret: entra.ClientSecret, Authority: login.URL}, store, log)
	surface := &fakeSurface{state: bridge.State{Rack: true}, subs: map[int]func(bridge.State, []bridge.Update){}}
	s := New(surface, gate, nil, log)
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	t.Cleanup(s.Close)
	return &station{&env{Server: s, surface: surface, url: "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"}, h.URL, login}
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
		if got := c.lands("/login/start"); got != "console" {
			t.Fatalf("login gave %s", got)
		}
	}
	return c
}

// send returns the answer to a request, after the redirects when follow is set.
func (c *person) send(r *http.Request, follow bool) (status int, to, body string) {
	c.t.Helper()
	client := *c.Client
	if !follow {
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	res, err := client.Do(r)
	if err != nil {
		c.t.Error(err) // not Fatal: also called outside the goroutine of the test
		return 0, "", ""
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Error(err)
	}
	return res.StatusCode, res.Header.Get("Location"), string(data)
}

func (c *person) request(method, path, body string) *http.Request {
	c.t.Helper()
	r, err := http.NewRequestWithContext(c.t.Context(), method, c.page+path, strings.NewReader(body))
	if err != nil {
		c.t.Error(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// lands returns the page that a browser ends up on, or the status when it is no page.
func (c *person) lands(path string) string {
	c.t.Helper()
	status, _, body := c.send(c.request(http.MethodGet, path, ""), true)
	for name, mark := range map[string]string{"login": `href="/login/start"`, "console": `id="panels"`, "manage": `class="manage"`} {
		if status == http.StatusOK && strings.Contains(body, mark) {
			return name
		}
	}
	return strconv.Itoa(status)
}

// change presses a button of the management page: one value to one address. It returns
// where the program sends the browser.
func (c *person) change(path, value string) string {
	c.t.Helper()
	_, to, _ := c.send(c.request(http.MethodPost, path, url.Values{"value": {value}}.Encode()), false)
	return to
}

func TestWhoSeesWhat(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger, manager, viewer := s.enter(t, entra.Person{}), s.enter(t, boss), s.enter(t, sam)
	tests := []struct{ path, stranger, viewer, manager string }{
		{"/", "login", "console", "console"},
		{"/login", "login", "console", "console"},
		{"/manage", "login", "console", "manage"},
		{"/manage?problem=invalid", "login", "console", "manage"},
		{"/js/app.js", "401", "200", "200"},
		{"/ws", "426", "426", "426"}, // an ordinary request cannot become a WebSocket
		{"/css/app.css", "200", "200", "200"},
		{"/js/page.js", "200", "200", "200"},
		{"/manage.html", "401", "404", "404"}, // the pages that the program fills in are no files
		{"/unknown", "401", "404", "404"},
	}
	for _, tt := range tests {
		for who, want := range map[*person]string{stranger: tt.stranger, viewer: tt.viewer, manager: tt.manager} {
			if got := who.lands(tt.path); got != want {
				t.Errorf("%s: %s, want %s", tt.path, got, want)
			}
		}
	}
	if _, _, body := stranger.send(stranger.request(http.MethodGet, `/login?problem="><script>x`, ""), true); strings.Contains(body, "<script>x") {
		t.Error("text of the address is in the page as code")
	}
	res, err := stranger.Get(s.page + "/login")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if policy := res.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(policy, "form-action 'self'") {
		t.Errorf("policy %q lets other sites show the page or receive its forms", policy)
	}

	// The socket tells a stranger to log in, and nothing else.
	conn, _, err := websocket.Dial(t.Context(), s.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if _, data, err := conn.Read(t.Context()); websocket.CloseStatus(err) != statusLogin {
		t.Errorf("a stranger got %q, %v", data, err)
	}
}

var (
	formPattern = regexp.MustCompile(`(?s)<form [^>]*>.*?</form>`)
	attrPattern = regexp.MustCompile(` (action|id|name)="([^"]*)"`)
)

// Every form of the management page sends one value to its own address, and the page has
// a place with the name that the program sends the browser back to.
func TestManagePage(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager := s.enter(t, boss)
	s.enter(t, sam)
	s.enter(t, entra.Person{ID: "id-kim", Name: "Kim", Account: "kim@example.org"})
	_, _, body := manager.send(manager.request(http.MethodGet, "/manage", ""), true)
	if !strings.Contains(body, "Sam &lt;b&gt;") || strings.Contains(body, "Sam <b>") {
		t.Error("a name is in the page as code")
	}
	var addresses []string
	for _, form := range formPattern.FindAllString(body, -1) {
		found := map[string][]string{}
		for _, m := range attrPattern.FindAllStringSubmatch(form, -1) {
			found[m[1]] = append(found[m[1]], html.UnescapeString(m[2]))
		}
		if len(found["action"]) != 1 || len(found["id"]) < 1 || found["action"][0] != "/manage/"+found["id"][0] {
			t.Errorf("form with address %q and name %q", found["action"], found["id"])
			continue
		}
		for _, name := range found["name"] {
			if name != "value" {
				t.Errorf("%s also sends %q", found["action"][0], name)
			}
		}
		addresses = append(addresses, found["id"][0])
	}
	want := []string{
		"settings/console", "settings/station", "settings/color", // the first manager has no buttons
		"people/id-sam/role", "people/id-sam/blocked", "people/id-kim/role", "people/id-kim/blocked",
	}
	if strings.Join(addresses, " ") != strings.Join(want, " ") {
		t.Errorf("forms for %q, want %q", addresses, want)
	}

	demo := New(s.surface, access.NewDemo(), nil, slog.New(slog.DiscardHandler))
	t.Cleanup(demo.Close)
	w := httptest.NewRecorder()
	demo.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/manage", http.NoBody))
	if page := w.Body.String(); !strings.Contains(page, "settings/station") || strings.Contains(page, "settings/console") || strings.Contains(page, "/logout") {
		t.Error("the demo must show the settings without the address of the console, and no way to log out")
	}
}

func TestManage(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger, manager, viewer := s.enter(t, entra.Person{}), s.enter(t, boss), s.enter(t, sam)
	const role, blocked, invalid = "/manage/people/id-sam/role", "/manage/people/id-sam/blocked", "/manage?problem=invalid"
	tests := []struct {
		name, path, value string
		who               *person
		to                string
	}{
		{"role by a viewer", role, "operate", viewer, "/"},
		{"setting by a viewer", "/manage/settings/station", "Mine", viewer, "/"},
		{"setting by a stranger", "/manage/settings/station", "Mine", stranger, "/"},
		{"role", role, "operate", manager, "/manage#people/id-sam/role"},
		{"unknown role", role, "owner", manager, invalid},
		{"unknown person", "/manage/people/other/role", "operate", manager, invalid},
		{"first manager", "/manage/people/id-boss/role", "operate", manager, invalid},
		{"console", "/manage/settings/console", "192.0.2.1", manager, "/manage#settings/console"},
		{"station", "/manage/settings/station", " Radio Two ", manager, "/manage#settings/station"},
		{"colour", "/manage/settings/color", "#112233", manager, "/manage#settings/color"},
		{"block", blocked, "true", manager, "/manage#people/id-sam/blocked"},
		{"role of somebody blocked", role, "manage", manager, "/manage#people/id-sam/role"},
		{"wrong address", "/manage/settings/console", "192.0.2.1 or so", manager, invalid},
		{"port that does not exist", "/manage/settings/console", "192.0.2.1:65536", manager, invalid},
		{"unknown setting", "/manage/settings/users", "x", manager, invalid},
	}
	for _, tt := range tests {
		if to := tt.who.change(tt.path, tt.value); to != tt.to {
			t.Errorf("%s: sent to %q, want %q", tt.name, to, tt.to)
		}
	}
	// A request cannot hold more than its one value, and half a request changes nothing.
	for name, body := range map[string]string{
		"other fields":   "console=192.0.2.9&color=%23ffffff&role=watch&blocked=false",
		"too much":       "value=" + strings.Repeat("x", maxBody),
		"without a body": "",
	} {
		if status, to, _ := manager.send(manager.request(http.MethodPost, "/manage/settings/station", body), false); status != http.StatusSeeOther || to != invalid {
			t.Errorf("%s: status %d, sent to %q", name, status, to)
		}
	}
	if _, to, _ := manager.send(manager.request(http.MethodPost, "/manage/settings/station", "value=Radio+Two&console=192.0.2.9&color=%23ffffff"), false); to != "/manage#settings/station" {
		t.Errorf("fields that ride along: sent to %q", to)
	}
	cut := httptest.NewRequestWithContext(t.Context(), http.MethodPost, s.page+"/manage/settings/station", io.MultiReader(strings.NewReader("value=Cut+off"), failing{}))
	cut.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range manager.Jar.Cookies(cut.URL) {
		cut.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, cut)
	if to := w.Header().Get("Location"); to != invalid {
		t.Errorf("a request that is cut off: sent to %q", to)
	}
	other := manager.request(http.MethodPost, "/manage/settings/station", "value=Other")
	other.Header.Set("Origin", "https://other.example")
	if status, _, _ := manager.send(other, false); status != http.StatusForbidden {
		t.Errorf("change from another site: status %d", status)
	}

	if got := s.gate.Store().Settings(); got != (access.Settings{Console: "192.0.2.1", Station: "Radio Two", Color: "#112233"}) {
		t.Errorf("settings %+v", got)
	}
	if u := s.gate.Store().Data().Users[1]; u.Role != access.Manage || !u.Blocked {
		t.Errorf("another role lifted the block: %+v", u)
	}
	if _, _, body := stranger.send(stranger.request(http.MethodGet, "/login", ""), true); !strings.Contains(body, "Radio Two") || !strings.Contains(body, "--brand: #112233") || strings.Contains(body, "192.0.2.1") {
		t.Error("login page must have the name and colour of the station, and not the address of the console")
	}
}

// failing is a connection that breaks.
type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

// A change of rights reaches an open page, ends operating and releases a held button.
func TestRightsOfAnOpenPage(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.pingEvery = 50 * time.Millisecond
	s.enter(t, boss)
	viewer := s.enter(t, sam)
	b := s.connect(t, viewer.Client)
	b.mustAnswer("no-right", false)
	if want := (message{T: "me", Name: sam.Name, Role: "watch"}); b.seen[0] != want {
		t.Errorf("first message %+v, want %+v", b.seen[0], want)
	}
	set := func(role access.Role, blocked bool) {
		t.Helper()
		store := s.gate.Store()
		if err := errors.Join(store.SetRole(boss.ID, sam.ID, role), store.SetBlocked(boss.ID, sam.ID, blocked)); err != nil {
			t.Fatal(err)
		}
	}
	want := []operation{{1, 1040, 1}, {1, 1040, 0}}
	hold := func() {
		t.Helper()
		b.until("the new role", func(m message) bool { return m.T == "me" && m.Role == "operate" })
		b.mustOperate()
		b.sensor(1, 1040, 1)
		s.eventually(t, time.Second, want[:len(want)-1])
	}

	set(access.Operate, false)
	hold()
	b.seen = nil
	set(access.Watch, false)
	b.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "no-right" })
	if watch := func(m message) bool { return m.T == "me" && m.Role == "watch" }; !slices.ContainsFunc(b.seen, watch) {
		b.until("the role", watch) // in the same frame or the next
	}
	s.eventually(t, time.Second, want)
	if err := s.gate.Store().SetSetting(boss.ID, "station", "Radio Two"); err != nil {
		t.Fatal(err)
	}
	b.until("the new name of the station", func(m message) bool { return m.T == "me" && m.Station == "Radio Two" })

	for name, end := range map[string]func(){
		"blocked":    func() { set(access.Operate, true) },
		"logged out": func() { viewer.send(viewer.request(http.MethodPost, "/logout", ""), true) },
	} {
		set(access.Operate, false)
		viewer = s.enter(t, sam)
		b = s.connect(t, viewer.Client)
		want = append(want, want[:2]...)
		hold()
		end()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		var err error
		for err == nil {
			_, _, err = b.conn.Read(ctx)
		}
		if websocket.CloseStatus(err) != statusLogin {
			t.Errorf("%s: %v, want to be sent to the login", name, err)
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
	s.enter(t, boss)
	manager := s.enter(t, sam)
	set := func(role access.Role) {
		if err := s.gate.Store().SetRole(boss.ID, sam.ID, role); err != nil {
			t.Error(err)
		}
	}
	for path, value := range map[string]string{"/manage/people/" + sam.ID + "/role": "manage", "/manage/settings/station": "Late"} {
		set(access.Manage)
		demoted := during(func() { set(access.Watch) })
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, s.page+path, io.MultiReader(demoted, strings.NewReader("value="+value)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range manager.Jar.Cookies(r.URL) {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if d := s.gate.Store().Data(); w.Header().Get("Location") != "/" || d.Users[1].Role != access.Watch || d.Settings.Station != "" {
			t.Errorf("%s: sent to %q, %+v", path, w.Header().Get("Location"), d)
		}
	}
}

func TestLostRoleStaysLost(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager, other := s.enter(t, boss), s.enter(t, sam)
	const role = "/manage/people/id-sam/role"
	manager.change(role, "manage")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 { // keeps asking for the role
				other.change(role, "manage")
			}
		})
	}
	manager.change(role, "watch")
	wg.Wait()
	if got := other.lands("/manage"); got != "console" {
		t.Errorf("%s after losing the role", got)
	}
}
