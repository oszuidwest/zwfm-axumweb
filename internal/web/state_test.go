// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
)

func TestStateNeedsTheKey(t *testing.T) {
	t.Parallel()
	const right = "0123456789abcdef0123456789abcdef"
	s := open(t)
	stranger, manager := s.enter(t, entra.Person{}), s.enter(t, boss)
	for _, tt := range []struct {
		name, key, header string
		who               *person
		want              int
	}{
		{"no key set", "", "Bearer ", stranger, http.StatusNotFound},
		{"right", right, "Bearer " + right, stranger, http.StatusOK},
		{"small letter", right, "bearer " + right, stranger, http.StatusOK},
		{"another scheme", right, "Basic " + right, stranger, http.StatusUnauthorized},
		{"wrong", right, "Bearer " + right[1:] + "0", stranger, http.StatusUnauthorized},
		{"beginning of the right one", right, "Bearer " + right[:31], stranger, http.StatusUnauthorized},
		{"none", right, "", stranger, http.StatusUnauthorized},
		{"only a login", right, "", manager, http.StatusUnauthorized},
	} {
		s.StateKey = tt.key // no request is under way
		status, _, body := tt.who.do(http.MethodGet, "/state?key="+right, "", "Authorization", tt.header)
		if status != tt.want || strings.Contains(body, "strips") != (tt.want == http.StatusOK) || strings.Contains(body, right) {
			t.Errorf("%s: status %d, want %d: %s", tt.name, status, tt.want, body)
		}
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.StateKey = "key"
	s.source.labels = Labels{1: {1041: "PFL", 1061: "On", 1057: "Start", 1069: "Stop"}} // module 2; no text for 1065
	for object, value := range map[uint16]any{1025: "Mod 2", 1029: "Mic 2", 1105: 536.0, 1061: 1.0, 1057: 0.0, 1065: 1.0, 1069: 1.0, 1106: 24.0} {
		s.surface.values = append(s.surface.values, bridge.Update{Panel: 1, Object: object, Value: value})
	}
	s.surface.values = append(s.surface.values, bridge.Update{Panel: 3, Object: 1041, Value: 1.0}, bridge.Update{Panel: 3, Object: 1048, Value: 0.0})
	stranger := s.enter(t, entra.Person{})
	const unknown = `{"panel":"Modules 1-4","display":["",""],"open":null,"level":null,"on":[]}`
	const closed = `{"panel":"Modules 1-4","display":["",""],"open":false,"level":null,"on":[]}`
	for state, want := range map[bridge.State]string{
		{Rack: true}: `{"console":true,"problem":"","red_lights":[true,null,null,null,null,null,null,false],"strips":[` + unknown +
			`,{"panel":"Modules 1-4","display":["Mod 2","Mic 2"],"open":true,"level":-10,"on":["On","Stop"]},` + closed + `,` + unknown + `]}`,
		{Problem: "no-connection"}: `{"console":false,"problem":"no-connection","red_lights":[],"strips":[]}`,
	} {
		s.surface.publish(state)
		if _, _, body := stranger.do(http.MethodGet, "/state", "", "Authorization", "Bearer key"); strings.TrimSpace(body) != want {
			t.Errorf("got  %s\nwant %s", body, want)
		}
	}
}

func TestLevel(t *testing.T) {
	t.Parallel()
	page, err := embedded.ReadFile("static/js/objects.js")
	if err != nil {
		t.Fatal(err)
	}
	var want [][2]float64
	m := regexp.MustCompile(`Axum\.CURVE = (.*);`).FindSubmatch(page)
	if len(m) != 2 || json.Unmarshal(m[1], &want) != nil || !slices.Equal(curve, want) {
		t.Errorf("the page has another curve: %s", m)
	}
	for _, tt := range []struct {
		position float64
		top      int
		want     float64
	}{
		{1023, 10, 10}, {1023, 0, 0}, {815, 10, 0}, {815, 0, -10}, {472, 10, -15}, {36, 0, -79.4}, {31, 10, -78.8},
	} {
		if got := level(tt.position, tt.top); got == nil {
			t.Errorf("position %v with top %d: closed, want %v", tt.position, tt.top, tt.want)
		} else if *got != tt.want {
			t.Errorf("position %v with top %d: %v, want %v", tt.position, tt.top, *got, tt.want)
		}
	}
	for _, tt := range []struct {
		position float64
		top      int
	}{{0, 10}, {30, 10}, {35, 0}} {
		if got := level(tt.position, tt.top); got != nil {
			t.Errorf("position %v with top %d: %v, want closed", tt.position, tt.top, *got)
		}
	}
}
