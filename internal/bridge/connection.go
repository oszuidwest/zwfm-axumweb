// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

const dialTimeout = 5 * time.Second

// connection is a UDP link with the gateway of the console. It serves no nodes of its
// own, because the bridge decides when they may speak.
type connection struct {
	*mambanet.Conn
	received chan mambanet.Message // closed when reading ends; err then tells why
	err      error
}

// dial opens a link that sends from localPort, unless that is 0.
func dial(ctx context.Context, address string, localPort int) (*connection, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := mambanet.Dial(ctx, address, localPort)
	if call, ok := errors.AsType[*os.SyscallError](err); ok && call.Syscall == "bind" {
		return nil, fmt.Errorf("local UDP port %d is not free, probably because another program uses it: %w", localPort, err)
	}
	if err != nil {
		return nil, err
	}
	c := &connection{Conn: conn, received: make(chan mambanet.Message)}
	go func() {
		defer close(c.received)
		// Without ctx, because the last releases go out after it has ended.
		c.err = c.Run(context.Background(), func(m mambanet.Message) { c.received <- m })
	}()
	return c, nil
}

func (c *connection) close() {
	_ = c.Close()
	for range c.received { // lets Run end
	}
}
