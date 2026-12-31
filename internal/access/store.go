// SPDX-License-Identifier: GPL-2.0-only

// Package access knows who may use the page. People log in with Microsoft and have
// a role. It also keeps the settings that a manager changes on the page.
package access

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Role is what somebody may do. Everybody of the tenant who logs in may watch.
type Role string

// The roles, each with everything of the one before it.
const (
	Watch   Role = "watch"
	Operate Role = "operate"
	Manage  Role = "manage"
)

// MayOperate reports whether the role may operate the console.
func (r Role) MayOperate() bool { return r == Operate || r == Manage }

// User is somebody who has logged in at least once.
type User struct {
	ID        string    `json:"id"` // of the account at Microsoft; it never changes
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Role      Role      `json:"role"`
	Blocked   bool      `json:"blocked"`
	Fixed     bool      `json:"fixed,omitempty"` // the first manager; not in the file, see Store.known
	LastLogin time.Time `json:"last_login"`
}

// Login is a line of the login history.
type Login struct {
	Time  time.Time `json:"time"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

// Settings are what a manager changes on the page.
type Settings struct {
	Console string `json:"console"` // address of the console
	Station string `json:"station"`
	Color   string `json:"color"` // of the station, like #1f56c8; may be empty
}

// Data is everything in the file.
type Data struct {
	Settings Settings `json:"settings"`
	Users    []User   `json:"users"`
	Logins   []Login  `json:"logins"` // newest first
}

const (
	maxLogins  = 500
	maxStation = 40
)

// Errors that the page explains.
var (
	ErrBlocked = errors.New("this account is blocked")
	ErrFixed   = errors.New("the first manager cannot be changed here")
	ErrInvalid = errors.New("invalid value")
	ErrUnknown = errors.New("unknown user")
)

var (
	hostPattern  = regexp.MustCompile(`^[A-Za-z0-9.-]+(:\d{1,5})?$`)
	colorPattern = regexp.MustCompile(`^#[0-9a-f]{6}$`) // as a browser writes it
)

// Store holds the data and writes every change to its file.
type Store struct {
	path  string // empty: only in memory
	admin string // ID of the first manager

	mu   sync.Mutex           // held during a change, also while the file is written
	data atomic.Pointer[Data] // replaced by every change, so reading never waits for the disk
}

// Open reads the file, which may not exist yet. The user with the ID admin always is a manager.
func Open(path, admin string) (*Store, error) {
	s := &Store{path: path, admin: admin}
	var d Data
	raw, err := os.ReadFile(path) //nolint:gosec // the user names this file
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = s.save(&d) // tells at once when the folder cannot be written
	case err == nil:
		err = json.Unmarshal(raw, &d)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.data.Store(&d)
	return s, nil
}

// known returns a user of the file with the rights they have. Those of the first manager
// come from the settings of the program, so they end when somebody else is named there.
func (s *Store) known(u User) User {
	if u.ID == s.admin {
		u.Role, u.Blocked, u.Fixed = Manage, false, true
	}
	return u
}

// save writes a new file and then renames it, so a crash leaves the old one whole.
func (s *Store) save(d *Data) error {
	if s.path == "" {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".axumweb-*") // only we can read it
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	err = enc.Encode(d)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// change applies f to a copy and keeps it only when it is on disk.
func (s *Store) change(f func(*Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.data.Load()
	next.Users, next.Logins = slices.Clone(next.Users), slices.Clone(next.Logins)
	if err := f(&next); err != nil {
		return err
	}
	if err := s.save(&next); err != nil {
		return err
	}
	s.data.Store(&next)
	return nil
}

func byID(d *Data, id string) int {
	return slices.IndexFunc(d.Users, func(u User) bool { return u.ID == id })
}

// Data returns everything, only for reading.
func (s *Store) Data() Data {
	d := *s.data.Load()
	d.Users = slices.Clone(d.Users)
	for i, u := range d.Users {
		d.Users[i] = s.known(u)
	}
	return d
}

// Settings returns the settings.
func (s *Store) Settings() Settings { return s.data.Load().Settings }

// SetSettings checks and keeps the settings. What is nil stays as it is, because another
// manager may just have changed that.
func (s *Store) SetSettings(console, station, color *string) error {
	return s.change(func(d *Data) error {
		n := &d.Settings
		for setting, value := range map[*string]*string{&n.Console: console, &n.Station: station, &n.Color: color} {
			if value != nil {
				*setting = strings.TrimSpace(*value)
			}
		}
		if n.Console != "" && !hostPattern.MatchString(n.Console) || n.Color != "" && !colorPattern.MatchString(n.Color) ||
			len([]rune(n.Station)) > maxStation {
			return ErrInvalid
		}
		return nil
	})
}

// SetUser changes the role of a user, or whether they are blocked. An empty role and a
// nil blocked stay as they are.
func (s *Store) SetUser(id string, role Role, blocked *bool) error {
	if role != "" && role != Watch && role != Operate && role != Manage {
		return ErrInvalid
	}
	return s.change(func(d *Data) error {
		i := byID(d, id)
		if i < 0 {
			return ErrUnknown
		}
		if id == s.admin {
			return ErrFixed
		}
		u := &d.Users[i]
		u.Role = cmp.Or(role, u.Role)
		if blocked != nil {
			u.Blocked = *blocked
		}
		return nil
	})
}

// user returns a user who may use the page.
func (s *Store) user(id string) (User, bool) {
	d := s.data.Load()
	i := byID(d, id)
	if i < 0 {
		return User{}, false
	}
	u := s.known(d.Users[i])
	return u, !u.Blocked
}

// login keeps who logged in. Somebody new may watch.
func (s *Store) login(id, name, email string, now time.Time) error {
	return s.change(func(d *Data) error {
		i := byID(d, id)
		if i < 0 {
			i = len(d.Users)
			d.Users = append(d.Users, User{ID: id, Role: Watch})
		}
		u := &d.Users[i]
		if s.known(*u).Blocked {
			return ErrBlocked
		}
		u.Name, u.Email, u.LastLogin = name, email, now
		d.Logins = slices.Insert(d.Logins[:min(len(d.Logins), maxLogins-1)], 0, Login{now, name, email})
		return nil
	})
}
