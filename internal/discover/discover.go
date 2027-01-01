// SPDX-License-Identifier: GPL-2.0-only

// Package discover reads from the console's database which panels there are.
package discover

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Panel is one hardware panel that has a software counterpart.
type Panel struct {
	Kind       string            // "fader", "monitor" or "meter"
	Unique     uint16            // unique id, the same for hardware and software panel
	Firmware   byte              // firmware major version, decides the object table; 0 if the console does not know it
	Title      string            // for example "Modules 1-4"
	Name       string            // in the database; the console stores what a panel answers (ap/address/main.c:206-235), so it must stay the same
	Configured bool              // the software panel has functions assigned on the console
	Labels     map[uint16]string // button text per object
	Top        int               // level at the top of the faders in dB: 0 or 10, the same for all panels
}

const (
	timeLimit = 10 * time.Second // for everything in one Read

	// sessionOptions make every write fail, and let the console stop a query that
	// takes longer than 5 seconds, even if we are gone.
	sessionOptions = "-c default_transaction_read_only=on -c statement_timeout=5000"

	// moduleCount is the number of modules of a console. Functions with a higher
	// number are for the module that is selected at that moment.
	moduleCount = 128
)

// kinds lists the hardware products that have a software panel. The query knows
// the software products.
var kinds = map[int]string{7: "fader", 8: "monitor", 26: "meter"}

// panelQuery returns a row per panel and assigned object, or one row for a panel
// without assigned objects. The assignments are those of the software panel if it
// has any for this firmware version, otherwise those of the hardware panel.
// A function can have a row per data type; the first one that fits the object counts.
const panelQuery = `
SELECT DISTINCT ON (p.product, p.id, n.object)
  p.product, p.id, COALESCE(p.firmware, 0), p.name, p.configured,
  n.object, (n.func).type, (n.func).seq, COALESCE(n.label, f.label),
  10 - COALESCE((SELECT level_reserve FROM global_config LIMIT 1), 0)::integer,
  COALESCE(NULLIF(p.software_name, ''), p.name)
FROM (
  SELECT (h.id).prod AS product, (h.id).id AS id, h.firm_major AS firmware, h.name AS name,
    h.addr AS hardware, s.addr AS software, (s.id).prod AS software_product, s.name AS software_name,
    EXISTS (SELECT 1 FROM node_config c WHERE c.addr = s.addr AND c.firm_major = h.firm_major) AS configured
  FROM addresses h
  LEFT JOIN addresses s ON (s.id).man = 1 AND (s.id).id = (h.id).id
    AND (s.id).prod = CASE (h.id).prod WHEN 7 THEN 1000 WHEN 8 THEN 1002 WHEN 26 THEN 1003 END
  WHERE h.active AND (h.id).man = 1 AND (h.id).prod IN (7, 8, 26)
    AND (h.parent).man = 1 AND (h.parent).prod = 25
) p
LEFT JOIN node_config n ON n.firm_major = p.firmware
  AND n.addr = CASE WHEN p.configured THEN p.software ELSE p.hardware END
LEFT JOIN templates t ON t.man_id = 1 AND t.firm_major = p.firmware AND t.number = n.object
  AND t.prod_id = CASE WHEN p.configured THEN p.software_product ELSE p.product END
LEFT JOIN functions f ON (f.func).type = (n.func).type AND (f.func).func = (n.func).func
  AND (f.rcv_type = t.sensor_type OR f.xmt_type = t.actuator_type)
ORDER BY p.product, p.id, n.object, f.pos`

// Read asks the console's database once. It only reads.
func Read(ctx context.Context, host string) ([]Panel, error) {
	return read(ctx, net.JoinHostPort(host, "5432"), timeLimit)
}

func read(ctx context.Context, address string, limit time.Duration) ([]Panel, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("the console is not reachable: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// Closing the connection is what ends a read or write that is waiting.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	rows, err := readRows(conn)
	switch {
	case err == nil:
		return panels(rows), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("the console's database does not answer: %w", ctx.Err())
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return nil, err
}

func readRows(conn net.Conn) ([][]string, error) {
	c, err := login(conn, "axum", "axum", sessionOptions)
	if e, ok := errors.AsType[*serverError](err); ok {
		if strings.HasPrefix(e.code, "28") { // invalid authorization
			return nil, errors.New("the console does not allow this computer to read its database")
		}
		return nil, fmt.Errorf("the console's database refuses the connection: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("connecting to the console's database: %w", err)
	}
	defer c.logout()

	rows, err := c.query(panelQuery)
	// Undefined table and undefined column.
	if e, ok := errors.AsType[*serverError](err); ok && (e.code == "42P01" || e.code == "42703") {
		return nil, errors.New("the software on the console is too old: its database misses a table or column that this program needs")
	}
	if err != nil {
		return nil, fmt.Errorf("reading the panels from the console's database: %w", err)
	}
	if slices.ContainsFunc(rows, func(row []string) bool { return len(row) != 11 }) { // panelQuery selects 11
		return nil, fmt.Errorf("reading the panels from the console's database: %w", errProtocol)
	}
	return rows, nil
}

// panels turns the rows of panelQuery into panels, sorted by kind and module.
func panels(rows [][]string) []Panel {
	type found struct {
		Panel
		product int
		modules []int
	}
	var all []*found
	for _, row := range rows {
		product, unique := number(row[0]), uint16(number(row[1])) // the console stores ids from 32768 as negative
		if len(all) == 0 || all[len(all)-1].product != product || all[len(all)-1].Unique != unique {
			all = append(all, &found{
				product:    product,
				Kind:       kinds[product],
				Unique:     unique,
				Firmware:   byte(number(row[2])),
				Title:      text(row[3]),
				Name:       row[10],
				Configured: row[4] == "t",
				Labels:     map[uint16]string{},
				Top:        number(row[9]),
			})
		}
		p := all[len(all)-1]
		object, function, sequence := number(row[5]), number(row[6]), number(row[7])
		if object < 0 || function < 0 {
			continue
		}
		if function == 0 && sequence >= 0 && sequence < moduleCount {
			p.modules = append(p.modules, sequence+1)
		}
		if label := text(row[8]); label != "" && !strings.EqualFold(label, "none") && !strings.EqualFold(label, "no label") {
			p.Labels[uint16(object)] = label
		}
	}

	for _, p := range all {
		slices.Sort(p.modules)
		p.modules = slices.Compact(p.modules)
		if p.Kind == "fader" && len(p.modules) > 0 {
			p.Title = moduleTitle(p.modules)
		}
		if p.Title == "" {
			p.Title = fmt.Sprintf("%s %d", p.Kind, p.Unique)
		}
	}
	slices.SortStableFunc(all, func(a, b *found) int {
		return cmp.Or(
			cmp.Compare(a.product, b.product),
			// Panels without modules come last.
			cmp.Compare(len(b.modules), 0)-cmp.Compare(len(a.modules), 0),
			slices.Compare(a.modules, b.modules),
		)
	})
	result := make([]Panel, len(all))
	for i, p := range all {
		result[i] = p.Panel
	}
	return result
}

// moduleTitle names sorted module numbers, for example "Modules 1-4, 9".
func moduleTitle(modules []int) string {
	if len(modules) == 1 {
		return fmt.Sprintf("Module %d", modules[0])
	}
	var ranges []string
	for i := 0; i < len(modules); {
		first := i
		for i++; i < len(modules) && modules[i] == modules[i-1]+1; i++ {
		}
		name := strconv.Itoa(modules[first])
		if i-first > 1 {
			name += "-" + strconv.Itoa(modules[i-1])
		}
		ranges = append(ranges, name)
	}
	return "Modules " + strings.Join(ranges, ", ")
}

// number reads an integer column. An empty column is -1.
func number(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// text cleans a text column. An old database does not always hold valid UTF-8.
func text(s string) string {
	return strings.TrimSpace(strings.ToValidUTF8(s, ""))
}
