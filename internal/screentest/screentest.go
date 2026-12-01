// Package screentest holds test helpers for the examples: a layout checker
// that proves a screen stays inside the usable columns, and a few wrappers
// around the fake 5250 terminal for end-to-end tests.
package screentest

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250"
	"github.com/moshix/go5250/internal/fake5250"
)

// WaitTime bounds every wait for the terminal.
const WaitTime = 3 * time.Second

// LastCol is the last column a screen may write into. On a 24x80 screen
// the last column is kept free (so 78); wide screens can use all of
// theirs.
func LastCol(cols int) int {
	if cols == 80 {
		return 78
	}
	return cols - 1
}

// cells returns how many screen cells s takes in the default code page.
func cells(s string) int {
	return go5250.Cells(nil, s)
}

// Check verifies that every field of screen, shown with values, stays
// inside columns 0..LastCol(cols) of its own row: the attribute cell, the
// text, input fields and the ending attribute the terminal writes after
// an input field. It also catches fields outside the screen (which the
// library would silently drop) and output text that runs into the next
// field.
func Check(t testing.TB, name string, screen go5250.Screen,
	values map[string]string, rows, cols int) {

	t.Helper()
	last := LastCol(cols)

	type item struct {
		f    go5250.Field
		addr int
	}
	var items []item
	for _, f := range screen {
		if f.Row < 0 || f.Row >= rows || f.Col < 0 || f.Col >= cols {
			t.Errorf("%s: field %q at %d,%d is outside the %dx%d screen",
				name, f.Name, f.Row, f.Col, rows, cols)
			continue
		}
		items = append(items, item{f, f.Row*cols + f.Col})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].addr < items[j].addr
	})

	for i, it := range items {
		f := it.f
		content := f.Content
		if v, ok := values[f.Name]; ok && f.Name != "" {
			content = v
		}
		next := -1
		if i+1 < len(items) {
			next = items[i+1].addr
		}
		where := name + ": field " + fieldName(f)

		if f.Col > last {
			t.Errorf("%s: attribute in column %d", where, f.Col)
			continue
		}

		if (f.Write || f.Bypass) && !f.AttributeOnly && !f.PositionOnly {
			length := f.Length
			if length == 0 {
				if next < 0 {
					t.Errorf("%s: input field without Length runs to "+
						"the end of the screen", where)
					continue
				}
				length = next - (it.addr + 1)
			}
			// Data cells are Col+1..Col+length, and the terminal puts a
			// normal attribute in the cell after the last one.
			end := f.Col + length
			endAttr := end + 1
			if next >= 0 && next == it.addr+1+length {
				endAttr = end // the next field's attribute is there anyway
			}
			if end > last || endAttr > last {
				t.Errorf("%s: input field ends in column %d (ending "+
					"attribute %d), limit %d", where, end, endAttr, last)
			}
			continue
		}

		n := cells(content)
		end := f.Col + n // attribute at Col, text Col+1..Col+n
		if f.PositionOnly {
			end = f.Col + n - 1 // no attribute cell
		}
		if end > last {
			t.Errorf("%s: text %q ends in column %d, limit %d", where,
				content, end, last)
		}
		// The library closes coloured or highlighted text with a normal
		// attribute in the cell after it, which must fit too.
		if n > 0 && !f.PositionOnly && nonNormal(f) && end+1 > last {
			t.Errorf("%s: text %q ends in column %d, its ending "+
				"attribute would be in %d, limit %d", where, content, end,
				end+1, last)
		}
		if next >= 0 && n > 0 && it.addr+(end-f.Col) >= next {
			t.Errorf("%s: text %q runs into the next field", where,
				content)
		}
	}
}

// nonNormal reports whether the library closes an output field with an
// ending attribute: ordinary fields that aren't plain green (0x20).
// AttributeOnly fields never get one, their look carries on on purpose.
func nonNormal(f go5250.Field) bool {
	if f.AttributeOnly {
		return false
	}
	plainColor := f.Color == go5250.DefaultColor || f.Color == go5250.Green
	return !plainColor || f.Highlighting != go5250.DefaultHighlight ||
		f.Intense || f.Hidden
}

func fieldName(f go5250.Field) string {
	s := ""
	if f.Name != "" {
		s = "\"" + f.Name + "\" "
	}
	return s + "at " + strconv.Itoa(f.Row) + "," + strconv.Itoa(f.Col)
}

// Long returns a string of n copies of "W", a convenient maximum-length
// value.
func Long(n int) string { return strings.Repeat("W", n) }

// NewTerminal connects a fake 5250 display to one end of a pipe and
// returns the other end for the server code under test. Both ends are
// closed when the test ends.
func NewTerminal(t testing.TB, opt fake5250.Options) (net.Conn,
	*fake5250.Terminal) {

	t.Helper()
	server, client := net.Pipe()
	if opt.Codec == nil {
		opt.Codec = go5250.Codepage037().(fake5250.Codec)
	}
	term := fake5250.New(client, opt)
	t.Cleanup(func() {
		client.Close()
		server.Close()
		go5250.Forget(server)
	})
	return server, term
}

// WaitReady waits until the terminal has a read pending and an unlocked
// keyboard, i.e. the host is waiting for the operator.
func WaitReady(t testing.TB, term *fake5250.Terminal) {
	t.Helper()
	if !term.Wait(WaitTime, func() bool {
		return term.ReadPending() != 0 && !term.KeyboardLocked()
	}) {
		t.Fatalf("terminal never became ready (read %02x, locked %v, "+
			"negatives %x)\n%s", term.ReadPending(), term.KeyboardLocked(),
			term.Negatives(), Dump(term))
	}
}

// WaitText waits until text shows up anywhere on the screen.
func WaitText(t testing.TB, term *fake5250.Terminal, text string) {
	t.Helper()
	if !term.Wait(WaitTime, func() bool {
		return strings.Contains(strings.Join(term.Screen(), "\n"), text)
	}) {
		t.Fatalf("%q never appeared on the screen:\n%s", text, Dump(term))
	}
}

// RowHas checks that row contains text.
func RowHas(t testing.TB, term *fake5250.Terminal, row int, text string) {
	t.Helper()
	if !strings.Contains(term.Row(row), text) {
		t.Errorf("row %d = %q, want it to contain %q", row, term.Row(row),
			text)
	}
}

// FindRow returns the first row containing text, or -1.
func FindRow(term *fake5250.Terminal, text string) int {
	for i, r := range term.Screen() {
		if strings.Contains(r, text) {
			return i
		}
	}
	return -1
}

// CheckTerminal verifies the terminal accepted every record and, on an 80
// column screen, that nothing but blanks, nulls and attributes is in
// column 79.
func CheckTerminal(t testing.TB, term *fake5250.Terminal) {
	t.Helper()
	if n := term.Negatives(); len(n) > 0 {
		t.Fatalf("negative responses: %x", n)
	}
	rows, cols := term.Size()
	if cols != 80 {
		return
	}
	for r := 0; r < rows; r++ {
		if c := term.Cell(r, 79); c > 0x40 {
			t.Errorf("row %d: text in column 79: %q", r, term.Row(r))
		}
	}
}

// Dump returns the screen with row numbers, for failure messages.
func Dump(term *fake5250.Terminal) string {
	var b strings.Builder
	for i, r := range term.Screen() {
		fmt.Fprintf(&b, "%02d |%s|\n", i, r)
	}
	return b.String()
}

// Press presses an AID key and fails the test if the terminal refused it.
func Press(t testing.TB, term *fake5250.Terminal, aid go5250.AID) {
	t.Helper()
	if err := term.PressAID(byte(aid)); err != nil {
		t.Fatalf("pressing %s: %v", go5250.AIDtoString(aid), err)
	}
}

// TypeAt types text at row/col and fails the test on error.
func TypeAt(t testing.TB, term *fake5250.Terminal, row, col int,
	text string) {

	t.Helper()
	if err := term.TypeAt(row, col, text); err != nil {
		t.Fatalf("typing %q at %d,%d: %v", text, row, col, err)
	}
}
