// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

const (
	dialTimeout  = 5 * time.Second
	writeTimeout = 5 * time.Second
)

// connection is a UDP socket for the gateway of the console. mambanet.Conn does not fit here:
// it closes the socket on a read error, before the bridge has sent the releases that are still
// waiting, and hands over the messages of one read separately. Between an on and an off of one
// button the bridge could then send a release that switches it on again.
type connection struct {
	conn net.Conn
	// received gives the messages of each read and is closed when reading ends;
	// err then tells why.
	received chan []mambanet.Message
	err      error
}

// dial opens a socket that sends from localPort, unless that is 0.
func dial(ctx context.Context, address string, localPort int) (*connection, error) {
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, strconv.Itoa(mambanet.Port))
	}
	d := net.Dialer{Timeout: dialTimeout, LocalAddr: &net.UDPAddr{Port: localPort}}
	conn, err := d.DialContext(ctx, "udp", address)
	if call, ok := errors.AsType[*os.SyscallError](err); ok && call.Syscall == "bind" {
		return nil, fmt.Errorf("local UDP port %d is not free, probably because another program uses it: %w", localPort, err)
	}
	if err != nil {
		return nil, err
	}
	c := &connection{conn: conn, received: make(chan []mambanet.Message)}
	go c.read()
	return c, nil
}

func (c *connection) read() {
	defer close(c.received)
	var decoder mambanet.Decoder
	buf := make([]byte, 4096)
	for {
		n, err := c.conn.Read(buf)
		if messages := decoder.Feed(buf[:n]); len(messages) > 0 {
			c.received <- messages
		}
		if err != nil {
			c.err = err
			return
		}
	}
}

// send writes one message per datagram.
func (c *connection) send(messages []mambanet.Message) error {
	for _, m := range messages {
		raw, err := m.MarshalBinary()
		if err != nil {
			return err
		}
		if err := c.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
			return err
		}
		if _, err := c.conn.Write(raw); err != nil {
			return err
		}
	}
	return nil
}

func (c *connection) close() {
	_ = c.conn.Close()
	for range c.received { // lets the reader end
	}
}
