// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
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
		if _, at, _ := c.do(http.MethodGet, "/login/start", ""); at != "/" {
			t.Fatalf("login ended at %s", at)
		}
	}
	return c
}

// do sends a request and returns where the browser ends up: the status, the address and the page.
func (c *person) do(method, path, body string, header ...string) (status int, at, page string) {
	c.t.Helper()
	r, err := http.NewRequestWithContext(c.t.Context(), method, c.page+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	res, err := c.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return res.StatusCode, strings.TrimPrefix(res.Request.URL.String(), c.page), string(data)
}

func TestWhoSeesWhat(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger, manager, viewer := s.enter(t, entra.Person{}), s.enter(t, boss), s.enter(t, sam)
	const login, console, manage = `200 href="/login/start"`, `200 id="panels"`, `200 class="manage"`
	tests := []struct{ path, stranger, viewer, manager string }{
		{"/", login, console, console},
		{"/login", login, console, console},
		{"/manage", login, console, manage},
		{"/manage?problem=invalid", login, console, manage},
		{"/js/app.js", "401", "200", "200"},
		{"/ws", "426", "426", "426"}, // an ordinary request cannot become a WebSocket
		{"/icon.png", "200", "200", "200"},
		{"/css/app.css", "200", "200", "200"},
		{"/js/page.js", "200", "200", "200"},
		{"/manage.html", "401", "404", "404"}, // the pages that the program fills in are no files
		{"/unknown", "401", "404", "404"},
	}
	for _, tt := range tests {
		for who, want := range map[*person]string{stranger: tt.stranger, viewer: tt.viewer, manager: tt.manager} {
			status, mark, _ := strings.Cut(want, " ")
			if got, _, page := who.do(http.MethodGet, tt.path, ""); strconv.Itoa(got) != status || !strings.Contains(page, mark) {
				t.Errorf("%s: status %d, want %s", tt.path, got, want)
			}
		}
	}
	if _, _, page := stranger.do(http.MethodGet, `/login?problem="><script>x`, ""); strings.Contains(page, "<script>x") {
		t.Error("text of the address is in the page as code")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/login", http.NoBody))
	if policy := w.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(policy, "form-action 'self'") {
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
	formPattern = regexp.MustCompile(`<form method="post" action="/manage/([^"]+)" id="([^"]+)"|<form`)
	namePattern = regexp.MustCompile(`<(?:input|button)[^>]* name="([^"]*)"`)
)

// Every form of the management page sends one value to the address with its name, and
// has that name itself: the program sends the browser back to it.
func TestManagePage(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager := s.enter(t, boss)
	s.enter(t, sam)
	_, _, page := manager.do(http.MethodGet, "/manage", "")
	if !strings.Contains(page, "Sam &lt;b&gt;") || strings.Contains(page, "Sam <b>") {
		t.Error("a name is in the page as code")
	}
	if !strings.Contains(page, "<span>"+Version+"</span> <a href=") {
		t.Error("the version or the link to a new one is missing")
	}
	var names []string
	for _, m := range formPattern.FindAllStringSubmatch(page, -1) {
		if m[1] == "" || m[1] != m[2] {
			t.Errorf("form %q", m)
		}
		names = append(names, m[1])
	}
	// The first manager has no buttons.
	if want := "settings/console settings/station settings/color people/id-sam/role people/id-sam/blocked"; strings.Join(names, " ") != want {
		t.Errorf("forms for %q, want %q", names, want)
	}
	for _, m := range namePattern.FindAllStringSubmatch(page, -1) {
		if m[1] != "value" {
			t.Errorf("a form also sends %q", m[1])
		}
	}
}

// What the answer to a change is. Which values are right is for the store.
func TestManage(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger, manager, viewer := s.enter(t, entra.Person{}), s.enter(t, boss), s.enter(t, sam)
	const station, invalid = "/manage/settings/station", "/manage?problem=invalid"
	for _, tt := range []struct {
		name, path, body string
		who              *person
		at               string
	}{
		{"role", "/manage/people/id-sam/role", "value=operate", manager, "/manage#people/id-sam/role"},
		{"console", "/manage/settings/console", "value=192.0.2.1", manager, "/manage#settings/console"},
		{"colour", "/manage/settings/color", "value=%23112233", manager, "/manage#settings/color"},
		{"port that does not exist", "/manage/settings/console", "value=192.0.2.1:65536", manager, invalid},
		// A request holds one value, and half a request changes nothing.
		{"other fields", station, "station=Mine&console=192.0.2.9&color=%23ffffff", manager, invalid},
		{"too much", station, "value=Mine&more=" + strings.Repeat("x", maxBody), manager, invalid},
		{"without a body", station, "", manager, invalid},
		{"spoiled", station, "value=Mine&console=%zz", manager, invalid},
		{"fields that ride along", station, "value=+Radio+Two+&console=192.0.2.9&color=%23ffffff", manager, "/manage#settings/station"},
		{"by a viewer", station, "value=Mine", viewer, "/"},
		{"by a stranger", station, "value=Mine", stranger, "/login"},
	} {
		if status, at, _ := tt.who.do(http.MethodPost, tt.path, tt.body); status != http.StatusOK || at != tt.at {
			t.Errorf("%s: status %d, ended at %q, want %q", tt.name, status, at, tt.at)
		}
	}
	if status, _, _ := manager.do(http.MethodPost, station, "value=Other", "Origin", "https://other.example"); status != http.StatusForbidden {
		t.Errorf("change from another site: status %d", status)
	}
	if d := s.gate.Store().Data(); d.Settings != (access.Settings{Console: "192.0.2.1", Station: "Radio Two", Color: "#112233"}) || d.Users[1].Role != access.Operate {
		t.Errorf("settings %+v, people %+v", d.Settings, d.Users)
	}
	if _, _, page := stranger.do(http.MethodGet, "/login", ""); !strings.Contains(page, "Radio Two") || !strings.Contains(page, "--brand: #112233") || strings.Contains(page, "192.0.2.1") {
		t.Error("login page must have the name and colour of the station, and not the address of the console")
	}
}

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
	set := func(name, value string) {
		t.Helper()
		if err := s.gate.Store().Set(boss.ID, name, value); err != nil {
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

	set("people/id-sam/role", "operate")
	hold()
	b.seen = nil
	set("people/id-sam/role", "watch")
	b.until("the reason", func(m message) bool { return m.T == "notice" && m.V == "no-right" })
	if watch := func(m message) bool { return m.T == "me" && m.Role == "watch" }; !slices.ContainsFunc(b.seen, watch) {
		b.until("the role", watch) // in the same frame or the next
	}
	s.eventually(t, time.Second, want)
	set("settings/station", "Radio Two")
	b.until("the new name of the station", func(m message) bool { return m.T == "me" && m.Station == "Radio Two" })

	for name, end := range map[string]func(){
		"blocked":    func() { set("people/id-sam/blocked", "true") },
		"logged out": func() { viewer.do(http.MethodPost, "/logout", "") },
	} {
		set("people/id-sam/blocked", "false")
		set("people/id-sam/role", "operate")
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

// Everybody sees who has the page open and who operates. More browsers of one person
// count once.
func TestPeople(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.pingEvery = 50 * time.Millisecond
	manager, viewer := s.enter(t, boss), s.enter(t, sam)
	first, second := s.connect(t, manager.Client), s.connect(t, viewer.Client)
	third := s.connect(t, viewer.Client)
	who := func(name string, operating, you bool) any {
		return map[string]any{"name": name, "operating": operating, "you": you}
	}
	sees := func(b *browser, want ...any) {
		t.Helper()
		b.until(fmt.Sprintf("people %v", want), func(m message) bool { return m.T == "people" && reflect.DeepEqual(m.V, want) })
	}
	sees(first, who("Boss", false, true), who("Sam <b>", false, false))
	sees(third, who("Boss", false, false), who("Sam <b>", false, true))
	first.mustOperate()
	sees(second, who("Boss", true, false), who("Sam <b>", false, true))
	second.conn.CloseNow() // still there in the other browser
	first.conn.CloseNow()
	sees(third, who("Sam <b>", false, true))

	renamed := sam
	renamed.Name = "Sam"
	s.enter(t, renamed)
	sees(third, who("Sam", false, true))
	for _, m := range third.seen {
		if m.T == "people" && len(m.V.([]any)) > 2 {
			t.Errorf("one person is in the list twice: %v", m.V)
		}
	}
}

// The status is for everybody, so it must not say more than this.
func TestStatus(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger := s.enter(t, entra.Person{})
	for state, want := range map[bridge.State]string{
		{}:                         `{"console":false,"problem":"","version":"dev"}`, // for a moment at the start
		{Rack: true}:               `{"console":true,"problem":"","version":"dev"}`,
		{Problem: "no-connection"}: `{"console":false,"problem":"no-connection","version":"dev"}`,
	} {
		s.surface.publish(state)
		if status, _, body := stranger.do("GET", "/status", ""); status != http.StatusOK || strings.TrimSpace(body) != want {
			t.Errorf("status %d: %s, want %s", status, body, want)
		}
	}
	if n := s.surface.subscribers(); n != 0 {
		t.Errorf("%d subscriptions are left", n)
	}
}
