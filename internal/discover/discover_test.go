// SPDX-License-Identifier: GPL-2.0-only

package discover

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeServer answers one session like PostgreSQL does, with the given messages
// after the login and after each statement. It sends every statement to statements.
func fakeServer(t *testing.T, greeting, selected []byte) (address string, statements chan string) {
	t.Helper()
	statements = make(chan string, 10)
	address = listen(t, func(conn net.Conn) {
		defer close(statements)
		var size uint32
		if binary.Read(conn, binary.BigEndian, &size) != nil {
			return
		}
		startup := make([]byte, size-4)
		if _, err := io.ReadFull(conn, startup); err != nil {
			return
		}
		if want := "\x00\x03\x00\x00user\x00axum\x00database\x00axum\x00" +
			"options\x00-c default_transaction_read_only=on -c statement_timeout=5000\x00client_encoding\x00UTF8\x00\x00"; string(startup) != want {
			t.Errorf("startup message %q, want %q", startup, want)
		}
		conn.Write(greeting)
		for {
			head := make([]byte, 5)
			if _, err := io.ReadFull(conn, head); err != nil || head[0] == 'X' {
				return
			}
			body := make([]byte, binary.BigEndian.Uint32(head[1:])-4)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			statements <- string(bytes.TrimSuffix(body, []byte{0}))
			conn.Write(selected)
		}
	})
	return address, statements
}

// listen runs serve for the first connection.
func listen(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		serve(conn)
	}()
	t.Cleanup(func() { l.Close(); <-done })
	return l.Addr().String()
}

func message(kind byte, body string) []byte {
	b := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(body)+4))
	return append(b, body...)
}

const null = "NULL"

func dataRow(columns ...string) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(columns)))
	for _, c := range columns {
		if c == null {
			b = append(b, 0xff, 0xff, 0xff, 0xff)
			continue
		}
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(c))), c...)
	}
	return message('D', string(b))
}

var (
	ready   = message('Z', "I")
	welcome = bytes.Join([][]byte{
		message('R', "\x00\x00\x00\x00"),
		message('S', "server_version\x008.3.23\x00"),
		message('K', "\x00\x00\x00\x01\x00\x00\x00\x02"),
		ready,
	}, nil)
)

func TestRead(t *testing.T) {
	// Columns: product, unique id, firmware, name, configured, object, function type, sequence, label, top, software name.
	tests := []struct {
		name string
		rows [][]string
		want []Panel
	}{
		{"no panels", nil, []Panel{}},
		{
			"panel without configuration",
			[][]string{{"26", "501", "2", "Test meter", "f", null, null, null, null, "10", "Soft Test meter"}},
			[]Panel{{Kind: "meter", Unique: 501, Top: 10, Firmware: 2, Title: "Test meter", Name: "Soft Test meter", Labels: map[uint16]string{}}},
		},
		{
			"faders that end at 0 dB",
			[][]string{{"7", "501", "2", "Test fader", "f", null, null, null, null, "0", "Soft Test fader"}},
			[]Panel{{Kind: "fader", Unique: 501, Top: 0, Firmware: 2, Title: "Test fader", Name: "Soft Test fader", Labels: map[uint16]string{}}},
		},
		{
			"sorted by kind and module, firmware 1 and 2",
			[][]string{
				{"7", "-25536", "2", "Spare", "f", null, null, null, null, "10", " Sp\xe9re "},
				{"7", "501", "2", "Right", "t", "1056", "0", "8", "PFL", "10", "Soft Right"},
				{"7", "501", "2", "Right", "t", "1057", "0", "9", "PFL", "10", "Soft Right"},
				{"7", "502", "1", "Left", "f", "1056", "0", "0", "PFL", "10", "Soft Left"},
				{"7", "502", "1", "Left", "f", "1057", "0", "1", "On", "10", "Soft Left"},
				{"8", "501", "1", "Test monitor", "t", "1024", "2", "0", "Dim", "10", "Soft Test monitor"},
			},
			[]Panel{
				{Kind: "fader", Unique: 502, Top: 10, Firmware: 1, Title: "Modules 1-2", Name: "Soft Left", Labels: map[uint16]string{1056: "PFL", 1057: "On"}},
				{Kind: "fader", Unique: 501, Top: 10, Firmware: 2, Title: "Modules 9-10", Name: "Soft Right", Configured: true, Labels: map[uint16]string{1056: "PFL", 1057: "PFL"}},
				{Kind: "fader", Unique: 40000, Top: 10, Firmware: 2, Title: "Spare", Name: " Sp\xe9re ", Labels: map[uint16]string{}},
				{Kind: "monitor", Unique: 501, Top: 10, Firmware: 1, Title: "Test monitor", Name: "Soft Test monitor", Configured: true, Labels: map[uint16]string{1024: "Dim"}},
			},
		},
		{
			"labels that are left out",
			[][]string{
				{"7", "501", "2", null, "t", "1056", "3", "0", "none", "10", null},
				{"7", "501", "2", null, "t", "1057", "3", "0", "No label", "10", null},
				{"7", "501", "2", null, "t", "1058", "3", "0", "", "10", null},
				{"7", "501", "2", null, "t", "1059", "3", "0", null, "10", null},
				{"7", "501", "2", null, "t", "1060", "-1", "0", "No function", "10", null},
				{"7", "501", "2", null, "t", "1061", "0", "128", " Selected\xff ", "10", null}, // the selected module is not a module number
			},
			[]Panel{{Kind: "fader", Unique: 501, Top: 10, Firmware: 2, Title: "fader 501", Configured: true, Labels: map[uint16]string{1061: "Selected"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selected := message('T', "\x00\x00")
			for _, row := range tt.rows {
				selected = append(selected, dataRow(row...)...)
			}
			selected = append(append(selected, message('C', "SELECT\x00")...), ready...)
			address, statements := fakeServer(t, welcome, selected)

			got, err := read(t.Context(), address, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
			for s := range statements {
				if s != panelQuery {
					t.Errorf("unexpected statement %q", s)
				}
			}
		})
	}
}

func TestModuleTitle(t *testing.T) {
	for want, modules := range map[string][]int{
		"Module 5":              {5},
		"Modules 1-4":           {1, 2, 3, 4},
		"Modules 1, 3, 5-6, 12": {1, 3, 5, 6, 12},
	} {
		if got := moduleTitle(modules); got != want {
			t.Errorf("moduleTitle(%v) = %q, want %q", modules, got, want)
		}
	}
}

func TestReadErrors(t *testing.T) {
	failure := func(code, text string) []byte {
		return message('E', "SFATAL\x00C"+code+"\x00M"+text+"\x00\x00")
	}
	tests := []struct {
		name               string
		greeting, selected []byte
		want               string
	}{
		{"not allowed", failure("28000", "no entry for this host"), nil,
			"the console does not allow this computer to read its database"},
		{"password", message('R', "\x00\x00\x00\x05salt"), nil,
			"the console does not allow this computer to read its database"},
		{"refused", failure("53300", "sorry, too many clients already"), nil,
			"the console's database refuses the connection: sorry, too many clients already"},
		{"missing table", welcome, failure("42P01", `relation "global_config" does not exist`),
			"the software on the console is too old: its database misses a table or column that this program needs"},
		{"missing column", welcome, failure("42703", "column n.firm_major does not exist"),
			"the software on the console is too old: its database misses a table or column that this program needs"},
		{"other error", welcome, failure("57014", "canceling statement due to statement timeout"),
			"reading the panels from the console's database: canceling statement due to statement timeout"},
		{"not PostgreSQL", []byte("HTTP/1.1 400 Bad Request\r\n\r\n"), nil,
			"connecting to the console's database: the answer is not from a PostgreSQL server"},
		{"row with too few columns", welcome, append(dataRow("7", "1"), ready...),
			"reading the panels from the console's database: the answer is not from a PostgreSQL server"},
		{"endless rows", welcome, bytes.Repeat(dataRow(strings.Repeat("x", 1<<19)), 33),
			"reading the panels from the console's database: unexpected EOF"},
		{"row that is cut off", welcome, message('D', "\x00\x02\x00\x00\x00\x09abc"),
			"reading the panels from the console's database: the answer is not from a PostgreSQL server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			address, _ := fakeServer(t, tt.greeting, tt.selected)
			_, err := read(t.Context(), address, 5*time.Second)
			if err == nil || err.Error() != tt.want {
				t.Errorf("got  %v\nwant %s", err, tt.want)
			}
		})
	}
}

func TestNotReachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close() // nothing listens on this port now
	_, err = read(t.Context(), l.Addr().String(), 5*time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "the console is not reachable: ") {
		t.Errorf("got %v", err)
	}
}

func TestSilentServer(t *testing.T) {
	silent := func(conn net.Conn) { io.Copy(io.Discard, conn) }
	t.Run("time limit", func(t *testing.T) {
		_, err := read(t.Context(), listen(t, silent), 50*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "the console's database does not answer") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		address := listen(t, func(conn net.Conn) {
			conn.Read(make([]byte, 1))
			cancel()
			silent(conn)
		})
		if _, err := read(ctx, address, time.Minute); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	})
}

// TestDatabase checks the query itself. It needs a PostgreSQL server where user
// axum can log in to database axum without a password, loaded with
// testdata/console.sql:
//
//	AXUM_TEST_DATABASE=127.0.0.1:5432 go test ./internal/discover
func TestDatabase(t *testing.T) {
	address := os.Getenv("AXUM_TEST_DATABASE")
	if address == "" {
		t.Skip("AXUM_TEST_DATABASE is not set")
	}
	got, err := read(t.Context(), address, timeLimit)
	if err != nil {
		t.Fatal(err)
	}
	want := []Panel{
		{Kind: "fader", Unique: 4001, Top: 10, Firmware: 2, Title: "Modules 1-4", Name: "Software fader", Configured: true, Labels: map[uint16]string{1056: "PFL", 1057: "On air"}},
		{Kind: "fader", Unique: 4002, Top: 10, Firmware: 1, Title: "Modules 5-6", Name: "Fader two", Labels: map[uint16]string{1056: "PFL", 1057: "On"}},
		{Kind: "fader", Unique: 40000, Top: 10, Firmware: 2, Title: "Fader high id", Name: "Fader high id", Labels: map[uint16]string{}},
		{Kind: "monitor", Unique: 4001, Top: 10, Firmware: 2, Title: "Desk monitor", Name: "Desk monitor", Labels: map[uint16]string{1024: "Dim", 1025: "Studio dim"}},
		{Kind: "meter", Unique: 4001, Top: 10, Title: "Desk meter", Name: "Desk meter", Labels: map[uint16]string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
