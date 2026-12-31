// SPDX-License-Identifier: GPL-2.0-only

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Version is filled in when a release is built.
var Version = "dev"

const releases = "https://api.github.com/repos/oszuidwest/zwfm-axumweb/releases/latest"

// followReleases looks once a day which release is the latest, for the management page.
func (s *Server) followReleases() {
	for {
		if tag, err := latestRelease(s.ctx, releases); err != nil {
			s.log.Warn("cannot see whether there is a new version", "error", err)
		} else {
			s.latest.Store(tag)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

// newVersion returns the latest release when that is another one than this, or nothing.
func (s *Server) newVersion() string {
	if tag, _ := s.latest.Load().(string); tag != Version {
		return tag
	}
	return ""
}

// released reports whether this is a normal release: not a build of a developer and not a
// trial version like v1.0.0-beta.1, which is newer than the latest release.
func released() bool { return strings.HasPrefix(Version, "v") && !strings.Contains(Version, "-") }

func latestRelease(ctx context.Context, address string) (tag string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	var release struct {
		Tag string `json:"tag_name"`
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answers %s", res.Status)
	}
	err = json.NewDecoder(res.Body).Decode(&release)
	return release.Tag, err
}
