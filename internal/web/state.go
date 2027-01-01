// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
)

type (
	stateAnswer struct {
		Console   bool         `json:"console"`
		Problem   string       `json:"problem"`
		RedLights []*bool      `json:"red_lights"` // nil: the console has not sent it
		Strips    []stripState `json:"strips"`
	}
	stripState struct {
		Panel   string    `json:"panel"`
		Display [2]string `json:"display"`
		Open    *bool     `json:"open"` // nil: the console has not sent the position
		On      []string  `json:"on"`   // texts of the buttons
	}
)

// state tells another program what the panels show, if it has the key.
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	if s.StateKey == "" {
		http.NotFound(w, r)
		return
	}
	scheme, given, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(given)), []byte(s.StateKey)) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "the key is missing or wrong", http.StatusUnauthorized)
		return
	}
	src, state, updates := s.now()
	answer := stateAnswer{Console: state.Rack, Problem: state.Problem, RedLights: []*bool{}, Strips: []stripState{}}
	if state.Rack { // without the console nothing is known
		values := map[key]any{}
		for _, u := range updates {
			values[key{u.Panel, u.Object}] = u.Value
		}
		for _, p := range src.surface.Panels() {
			switch {
			case !p.Configured:
			case p.Kind == "fader":
				answer.Strips = append(answer.Strips, strips(p, values, src.labels[p.N])...)
			case p.Kind == "meter":
				for object := uint16(1041); object <= 1048; object++ {
					var light *bool
					if value := values[key{p.N, object}]; value != nil {
						light = new(value == 1.0)
					}
					answer.RedLights = append(answer.RedLights, light)
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer) // the caller may be gone
}

// strips reads the four strips of a fader panel.
func strips(p bridge.Panel, values map[key]any, labels map[uint16]string) []stripState {
	list := make([]stripState, 4)
	for i := range list {
		object := func(first int) key { return key{p.N, uint16(first + i)} }
		strip := &list[i]
		strip.Panel, strip.On = p.Title, []string{}
		strip.Display[0], _ = values[object(1024)].(string)
		strip.Display[1], _ = values[object(1028)].(string)
		if position, ok := values[object(1104)].(float64); ok {
			// The console takes a fader for closed at -80 dB, also for its red lights (engine.c:14852).
			// That is position 30 with +10 dB at the top, and 35 with 0 dB.
			strip.Open = new(position >= float64(35-p.Top/2))
		}
		for first := 1040; first < 1072; first += 4 {
			if button := object(first); values[button] == 1.0 && labels[button.object] != "" {
				strip.On = append(strip.On, labels[button.object])
			}
		}
	}
	return list
}
