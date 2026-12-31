// SPDX-License-Identifier: GPL-2.0-only

// Package access knows who may use the page. People log in with Microsoft and have
// a role. It also keeps the settings that a manager changes on the page.
package access

import (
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
	Fixed     bool      `json:"fixed"` // the first manager, named in the settings of the program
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
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// Store holds the data and writes every change to its file.
type Store struct {
	path  string // empty: only in memory
	admin string // account name of the first manager

	mu   sync.Mutex
	data Data
	// moved gets a signal when the address of the console changes.
	moved chan struct{}
}

// Open reads the file, which may not exist yet. admin always is a manager.
func Open(path, admin string) (*Store, error) {
	s := &Store{path: path, admin: admin, moved: make(chan struct{}, 1)}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the user names this file
	if errors.Is(err, fs.ErrNotExist) {
		err = s.save(&s.data) // tells at once when the folder cannot be written
		return s, err
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range s.data.Users {
		s.mark(&s.data.Users[i])
	}
	return s, nil
}

// mark makes the first manager a manager, also after somebody else was named.
func (s *Store) mark(u *User) {
	if u.Fixed = strings.EqualFold(u.Email, s.admin); u.Fixed {
		u.Role, u.Blocked = Manage, false
	}
}

// save writes a new file and then renames it, so a crash leaves the old one whole.
func (s *Store) save(d *Data) error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".axumweb-*") // only we can read it
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(append(raw, '\n'))
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// change applies f to a copy and keeps it only when it is on disk.
func (s *Store) change(f func(*Data) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Users, next.Logins = slices.Clone(next.Users), slices.Clone(next.Logins)
	if err := f(&next); err != nil {
		return err
	}
	if err := s.save(&next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func byID(d *Data, id string) int {
	return slices.IndexFunc(d.Users, func(u User) bool { return u.ID == id })
}

// Data returns a copy of everything.
func (s *Store) Data() Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data
	d.Users, d.Logins = slices.Clone(d.Users), slices.Clone(d.Logins)
	return d
}

// Settings returns the settings.
func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

// Moved gets a signal when the address of the console changes.
func (s *Store) Moved() <-chan struct{} { return s.moved }

// SetSettings checks and keeps the settings.
func (s *Store) SetSettings(n Settings) error {
	n.Console, n.Station = strings.TrimSpace(n.Console), strings.TrimSpace(n.Station)
	if n.Console != "" && !hostPattern.MatchString(n.Console) || n.Color != "" && !colorPattern.MatchString(n.Color) ||
		len([]rune(n.Station)) > maxStation {
		return ErrInvalid
	}
	moved := false
	err := s.change(func(d *Data) error {
		moved = d.Settings.Console != n.Console
		d.Settings = n
		return nil
	})
	if err == nil && moved {
		select {
		case s.moved <- struct{}{}:
		default:
		}
	}
	return err
}

// SetUser changes the role of a user, or blocks them.
func (s *Store) SetUser(id string, role Role, blocked bool) error {
	if role != Watch && role != Operate && role != Manage {
		return ErrInvalid
	}
	return s.change(func(d *Data) error {
		i := byID(d, id)
		if i < 0 {
			return ErrUnknown
		}
		if d.Users[i].Fixed {
			return ErrFixed
		}
		d.Users[i].Role, d.Users[i].Blocked = role, blocked
		return nil
	})
}

// user returns a user who may use the page.
func (s *Store) user(id string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := byID(&s.data, id)
	if i < 0 || s.data.Users[i].Blocked {
		return User{}, false
	}
	return s.data.Users[i], true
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
		u.Name, u.Email = name, email
		s.mark(u)
		if u.Blocked {
			return ErrBlocked
		}
		u.LastLogin = now
		d.Logins = append([]Login{{now, name, email}}, d.Logins[:min(len(d.Logins), maxLogins-1)]...)
		return nil
	})
}
