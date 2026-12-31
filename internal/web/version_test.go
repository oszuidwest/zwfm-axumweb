// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oszuidwest/zwfm-axumweb/internal/bridge"
	"github.com/oszuidwest/zwfm-axumweb/lab/entra"
)

func TestLatestRelease(t *testing.T) {
	t.Parallel()
	for answer, want := range map[string]string{`{"tag_name":"v1.2.0","draft":false}`: "v1.2.0", `{"tag_name":`: "", "": ""} {
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if answer == "" {
				w.WriteHeader(http.StatusForbidden)
			}
			_, _ = w.Write([]byte(answer))
		}))
		tag, err := latestRelease(t.Context(), h.URL)
		if tag != want || (err == nil) != (want != "") {
			t.Errorf("answer %q: got %q, %v", answer, tag, err)
		}
		h.Close()
	}
}

func TestNewVersionIsOnTheManagementPage(t *testing.T) {
	t.Parallel()
	s := open(t)
	manager := s.enter(t, boss)
	for tag, want := range map[string]bool{Version: false, "v1.2.0": true} {
		s.latest.Store(tag)
		if _, _, page := manager.do("GET", "/manage", ""); strings.Contains(page, "newVersion") != want {
			t.Errorf("latest release %s: notice %v, want %v", tag, !want, want)
		}
	}
}

// The status is for everybody, so it must not say more than this.
func TestStatus(t *testing.T) {
	t.Parallel()
	s := open(t)
	stranger := s.enter(t, entra.Person{})
	for state, want := range map[bridge.State]string{
		{Rack: true}:               `{"console":true,"problem":"","version":"dev"}`,
		{Problem: "no-connection"}: `{"console":false,"problem":"no-connection","version":"dev"}`,
	} {
		s.surface.publish(state)
		if status, _, body := stranger.do("GET", "/status", ""); status != http.StatusOK || strings.TrimSpace(body) != want {
			t.Errorf("status %d: %s, want %s", status, body, want)
		}
	}
}
