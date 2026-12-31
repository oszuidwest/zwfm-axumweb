// SPDX-License-Identifier: GPL-2.0-only

// Package access knows who may use the page. People log in with Microsoft and have
// a role. It also keeps the settings that a manager changes on the page.
package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// Roles lists the roles in that order.
var Roles = []Role{Watch, Operate, Manage}

// MayOperate reports whether the role may operate the console.
func (r Role) MayOperate() bool { return r == Operate || r == Manage }

// User is somebody who has logged in at least once.
type User struct {
	ID        string    `json:"id"` // of the account at Microsoft; it never changes
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Role      Role      `json:"role"`
	Blocked   bool      `json:"blocked"`
	Fixed     bool      `json:"-"` // the first manager, see Store.known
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
	ErrBlocked   = errors.New("this account is blocked")
	ErrForbidden = errors.New("only for managers")
	ErrInvalid   = errors.New("invalid value")
)

var (
	hostPattern  = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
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

// manage applies a change of a manager. Whether by is one is decided here, in the same
// step as the change: a request that was under way when the role was taken away, or
// that races with it, finds the role gone.
func (s *Store) manage(by string, f func(*Data) error) error {
	return s.change(func(d *Data) error {
		if u, ok := s.find(d, by); !ok || u.Role != Manage {
			return ErrForbidden
		}
		return f(d)
	})
}

// validConsole reports whether an address is a name or an IP address, with or without
// the UDP port of the gateway.
func validConsole(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return hostPattern.MatchString(address)
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err == nil && hostPattern.MatchString(host)
}

// SetSetting lets a manager change one setting: "console", "station" or "color".
func (s *Store) SetSetting(by, name, value string) error {
	value = strings.TrimSpace(value)
	return s.manage(by, func(d *Data) error {
		ok := false
		switch n := &d.Settings; name {
		case "console":
			n.Console, ok = value, value == "" || validConsole(value)
		case "station":
			n.Station, ok = value, len([]rune(value)) <= maxStation
		case "color":
			n.Color, ok = value, colorPattern.MatchString(value)
		}
		if !ok {
			return ErrInvalid
		}
		return nil
	})
}

// SetRole lets a manager change what somebody may do.
func (s *Store) SetRole(by, id string, role Role) error {
	if !slices.Contains(Roles, role) {
		return ErrInvalid
	}
	return s.person(by, id, func(u *User) { u.Role = role })
}

// SetBlocked lets a manager block somebody, or lift that.
func (s *Store) SetBlocked(by, id string, blocked bool) error {
	return s.person(by, id, func(u *User) { u.Blocked = blocked })
}

// person lets a manager change somebody. Not the first manager, so there is always one.
func (s *Store) person(by, id string, f func(*User)) error {
	return s.manage(by, func(d *Data) error {
		i := byID(d, id)
		if i < 0 || id == s.admin {
			return ErrInvalid
		}
		f(&d.Users[i])
		return nil
	})
}

// find returns a user as they are in d, and whether they may use the page.
func (s *Store) find(d *Data, id string) (User, bool) {
	i := byID(d, id)
	if i < 0 {
		return User{}, false
	}
	u := s.known(d.Users[i])
	return u, !u.Blocked
}

// user returns a user who may use the page.
func (s *Store) user(id string) (User, bool) { return s.find(s.data.Load(), id) }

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
