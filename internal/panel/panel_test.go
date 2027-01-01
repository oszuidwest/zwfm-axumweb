// SPDX-License-Identifier: GPL-2.0-only

package panel

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/oszuidwest/mambanet-go"
)

// testdata/objects.txt was made by compiling the tables of Axum4FBPFrm_1.cpp,
// Axum4FBPFrm_2.cpp, AxumCRMFrm_1.cpp, AxumCRMFrm_2.cpp and AxumMeterFrm_8.cpp with
// the codec of libmbn.
// Each line has the panel, the firmware version, the object number, the update
// frequency and the frame libmbn sends as object information, so it covers name,
// type, size, range and default.
func TestTablesEqualOriginal(t *testing.T) {
	raw, err := os.ReadFile("testdata/objects.txt")
	if err != nil {
		t.Fatal(err)
	}
	type table struct {
		kind     string
		firmware byte
	}
	seen := map[table]int{}
	for line := range strings.Lines(string(raw)) {
		var id table
		var number uint16
		var frequency byte
		var frame string
		if _, err := fmt.Sscan(line, &id.kind, &id.firmware, &number, &frequency, &frame); err != nil {
			t.Fatal(err)
		}
		seen[id]++
		kind, ok := Lookup(id.kind, id.firmware)
		if !ok {
			t.Fatalf("no table for %v", id)
		}
		if id.firmware == 1 && Hidden(id.kind, number) {
			// Version 1 of the original leaves out an argument here and announces
			// whatever is in memory. These objects are never used.
			continue
		}
		t.Run(fmt.Sprintf("%s %d object %d", id.kind, id.firmware, number), func(t *testing.T) {
			want, err := hex.DecodeString(frame)
			if err != nil {
				t.Fatal(err)
			}
			ask, err := mambanet.ObjectMessage{Number: number, Action: mambanet.GetInfo}.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			node := mambanet.Node{Identity: mambanet.Identity{Manufacturer: 1, Product: kind.Product, Unique: 1}, Objects: kind.Objects}
			assign, _ := mambanet.AddressMessage{
				Identity: node.Identity, Action: mambanet.AddressAssign, Address: 4, Services: mambanet.ServiceValid,
			}.MarshalBinary()
			if _, err := node.Handle(mambanet.Message{To: mambanet.Broadcast, From: 1, Data: assign}, time.Now()); err != nil {
				t.Fatal(err)
			}
			out, err := node.Handle(mambanet.Message{To: 4, From: 2, ID: 7, Type: mambanet.TypeObject, Data: ask}, time.Now())
			if err != nil || len(out) != 1 {
				t.Fatalf("answer: %v %v", out, err)
			}
			got, err := out[0].MarshalBinary()
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("object information\n got %x\nwant %x (%v)", got, want, err)
			}
			if f := kind.Objects[number-mambanet.FirstObject].Frequency; f != frequency {
				t.Errorf("frequency %d, want %d", f, frequency)
			}
		})
	}
	// The console deletes and rewrites its own table when this number differs.
	for id, want := range map[table]int{{"fader", 1}: 120, {"fader", 2}: 120, {"monitor", 1}: 65, {"monitor", 2}: 65, {"meter", 8}: 136} {
		kind, _ := Lookup(id.kind, id.firmware)
		if len(kind.Objects) != want || seen[id] != want {
			t.Errorf("%v: %d objects here, %d in the original, want %d", id, len(kind.Objects), seen[id], want)
		}
	}
}

func TestLookup(t *testing.T) {
	for _, tt := range []struct {
		kind     string
		firmware byte
		product  uint16 // 0: no table
	}{
		{"fader", 1, 1000}, {"fader", 2, 1000}, {"monitor", 1, 1002}, {"monitor", 2, 1002}, {"meter", 8, 1003},
		{"fader", 0, 0}, {"fader", 3, 0}, {"monitor", 3, 0}, {"meter", 2, 0},
	} {
		kind, ok := Lookup(tt.kind, tt.firmware)
		if ok != (tt.product != 0) || kind.Product != tt.product {
			t.Errorf("%s firmware %d: product %d %v, want %d", tt.kind, tt.firmware, kind.Product, ok, tt.product)
		}
	}
}

func TestHidden(t *testing.T) {
	for name, k := range map[string]Kind{"fader": fader(), "monitor": monitor(), "meter": meter()} {
		for i, o := range k.Objects {
			hidden := Hidden(name, mambanet.FirstObject+uint16(i))
			if name == "meter" { // nothing on it can be operated
				if o.Sensor.Type != mambanet.NoData && !hidden {
					t.Errorf("%q of the meter panel can be operated", o.Description)
				}
			} else if hidden != strings.HasPrefix(o.Description, "Chipcard") {
				t.Errorf("%s %q: hidden %v", name, o.Description, hidden)
			}
		}
	}
}

func TestButtonOutsideTheTable(t *testing.T) {
	if Button("fader", 1023) || Button("fader", 1144) || Button("", 1024) {
		t.Error("an object that does not exist is a button")
	}
}
