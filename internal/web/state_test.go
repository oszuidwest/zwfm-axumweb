// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"net/http"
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
		{"small letter and two spaces", right, "bearer  " + right, stranger, http.StatusOK},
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
	s.surface.labels = map[int]map[uint16]string{1: {1041: "PFL", 1061: "On", 1057: "Start", 1069: "Stop"}} // module 2; no text for 1065
	for object, value := range map[uint16]any{1025: "Mod 2", 1029: "Mic 2", 1105: 536.0, 1061: 1.0, 1057: 0.0, 1065: 1.0, 1069: 1.0, 1106: 24.0} {
		s.surface.values = append(s.surface.values, bridge.Update{Panel: 1, Object: object, Value: value})
	}
	s.surface.values = append(s.surface.values, bridge.Update{Panel: 3, Object: 1041, Value: 1.0}, bridge.Update{Panel: 3, Object: 1048, Value: 0.0})
	stranger := s.enter(t, entra.Person{})
	const unknown = `{"panel":"Modules 1-4","display":["",""],"open":null,"on":[]}`
	const closed = `{"panel":"Modules 1-4","display":["",""],"open":false,"on":[]}`
	for state, want := range map[bridge.State]string{
		{Rack: true}: `{"console":true,"problem":"","red_lights":[true,null,null,null,null,null,null,false],"strips":[` + unknown +
			`,{"panel":"Modules 1-4","display":["Mod 2","Mic 2"],"open":true,"on":["On","Stop"]},` + closed + `,` + unknown + `]}`,
		{Problem: "no-connection"}: `{"console":false,"problem":"no-connection","red_lights":[],"strips":[]}`,
	} {
		s.surface.publish(state)
		if _, _, body := stranger.do(http.MethodGet, "/state", "", "Authorization", "Bearer key"); strings.TrimSpace(body) != want {
			t.Errorf("got  %s\nwant %s", body, want)
		}
	}
}

// A fader is open from about -80 dB, for both scales of the console.
func TestOpen(t *testing.T) {
	t.Parallel()
	for top, first := range map[int]float64{0: 35, 10: 30} {
		got := strips(bridge.Panel{N: 1, Top: top}, map[key]any{{1, 1104}: first - 1, {1, 1105}: first})
		if *got[0].Open || !*got[1].Open {
			t.Errorf("top %d: open at %v is %v, at %v %v", top, first-1, *got[0].Open, first, *got[1].Open)
		}
	}
}
