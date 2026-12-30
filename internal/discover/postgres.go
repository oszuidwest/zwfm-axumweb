// SPDX-License-Identifier: GPL-2.0-only

package discover

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
)

// maxMessage limits one message from the server. Real ones are far smaller, so a
// longer one means that something else than PostgreSQL is answering.
const maxMessage = 1 << 20

// maxSession limits all messages of one session together. A large console needs far less.
const maxSession = 16 << 20

var errProtocol = errors.New("the answer is not from a PostgreSQL server")

// serverError is an error that the server reported.
type serverError struct {
	code    string // SQLSTATE
	message string
}

func (e *serverError) Error() string { return e.message }

// client speaks the part of the PostgreSQL protocol 3.0 that a query without
// parameters needs. Consoles run PostgreSQL 8.3; current versions still speak 3.0.
type client struct {
	conn net.Conn
	r    *bufio.Reader
}

// login starts a session without a password. The options are server settings that
// hold from the first moment of the session.
func login(conn net.Conn, user, database, options string) (*client, error) {
	c := &client{conn: conn, r: bufio.NewReader(io.LimitReader(conn, maxSession))}
	body := binary.BigEndian.AppendUint32(nil, 3<<16) // protocol 3.0
	for _, s := range []string{"user", user, "database", database, "options", options, "client_encoding", "UTF8", ""} {
		body = append(append(body, s...), 0)
	}
	if err := c.send(nil, body); err != nil {
		return nil, err
	}
	_, err := c.result()
	return c, err
}

// query runs one statement and returns its rows as text. NULL becomes "".
func (c *client) query(statement string) ([][]string, error) {
	if err := c.send([]byte{'Q'}, append([]byte(statement), 0)); err != nil {
		return nil, err
	}
	return c.result()
}

// logout tells the server that the session ends, so it does not log a lost client.
func (c *client) logout() { _ = c.send([]byte{'X'}, nil) }

// send writes one message. Only the first message of a session has no kind.
func (c *client) send(kind, body []byte) error {
	message := binary.BigEndian.AppendUint32(kind, uint32(len(body)+4))
	_, err := c.conn.Write(append(message, body...))
	return err
}

// result reads until the server is ready for the next statement. After an error
// the session cannot be used any more.
func (c *client) result() ([][]string, error) {
	var rows [][]string
	for {
		var head [5]byte
		if _, err := io.ReadFull(c.r, head[:]); err != nil {
			return nil, err
		}
		size := binary.BigEndian.Uint32(head[1:])
		if size < 4 || size > maxMessage {
			return nil, errProtocol
		}
		body := make([]byte, size-4)
		if _, err := io.ReadFull(c.r, body); err != nil {
			return nil, err
		}
		switch head[0] {
		case 'R': // authentication, 0 means accepted
			if len(body) < 4 {
				return nil, errProtocol
			}
			if binary.BigEndian.Uint32(body) != 0 {
				return nil, &serverError{code: "28000", message: "a password is needed"}
			}
		case 'D':
			row, err := parseRow(body)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		case 'E':
			return nil, parseError(body)
		case 'Z':
			return rows, nil
		}
	}
}

// parseRow reads a column count, and a length and text per column. Length -1 is NULL.
func parseRow(b []byte) ([]string, error) {
	if len(b) < 2 {
		return nil, errProtocol
	}
	row := make([]string, binary.BigEndian.Uint16(b))
	b = b[2:]
	for i := range row {
		if len(b) < 4 {
			return nil, errProtocol
		}
		size := int(int32(binary.BigEndian.Uint32(b)))
		b = b[4:]
		if size == -1 {
			continue
		}
		if size < 0 || size > len(b) {
			return nil, errProtocol
		}
		row[i], b = string(b[:size]), b[size:]
	}
	return row, nil
}

// parseError reads fields that each have a letter and a text ending in a zero byte.
func parseError(b []byte) *serverError {
	e := &serverError{message: "unknown error"}
	for field := range strings.SplitSeq(string(b), "\x00") {
		if field == "" {
			continue
		}
		switch field[0] {
		case 'C':
			e.code = field[1:]
		case 'M':
			e.message = field[1:]
		}
	}
	return e
}
