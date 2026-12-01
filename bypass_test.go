package go5250

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

func TestBypassFFW(t *testing.T) {
	for _, tc := range []struct {
		name   string
		f      Field
		b1, b2 byte
	}{
		// Bypass bit, no MDT, with or without Write.
		{"bypass", Field{Bypass: true}, 0x60, 0x00},
		{"bypass write", Field{Bypass: true, Write: true}, 0x60, 0x00},
		// The shift type and the other options are still encoded.
		{"bypass numeric dup", Field{Bypass: true, NumericOnly: true,
			Dup: true}, 0x73, 0x00},
		{"bypass signed upper", Field{Bypass: true, Signed: true,
			Uppercase: true}, 0x67, 0x20},
		// An ordinary Write field keeps its MDT and no bypass bit.
		{"write", Field{Write: true}, 0x48, 0x00},
	} {
		b1, b2 := fieldFFW(&tc.f)
		if b1 != tc.b1 || b2 != tc.b2 {
			t.Errorf("%s: got %02x %02x, want %02x %02x", tc.name, b1, b2,
				tc.b1, tc.b2)
		}
		if tc.f.Bypass && b1&FFW1MDT != 0 {
			t.Errorf("%s: MDT set on a bypass field", tc.name)
		}
	}
}

func TestBypassGolden(t *testing.T) {
	s := Screen{
		{Row: 0, Col: 0, Bypass: true, Length: 5, Content: "ab",
			Highlighting: Underscore},
		{Row: 0, Col: 10, Write: true, Name: "w", Length: 3},
	}
	data, op, lay := mustBuild(t, s, nil,
		ScreenOpts{CursorRow: 0, CursorCol: 11})
	hexEq(t, data, []byte{
		0x04, 0x40,
		0x04, 0x11, 0x00, 0x08,
		0x01, 0x07, 0x00, 0x00, 0x00, 0x18, 0x00, 0x00, 0x00,
		// SF: FFW 60 00 (bypass, no MDT), underscore, length 5, "ab".
		0x11, 0x01, 0x01, 0x1d, 0x60, 0x00, 0x24, 0x00, 0x05, 0x81, 0x82,
		0x11, 0x01, 0x0b, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x03,
		0x13, 0x01, 0x0c,
		0x04, 0x52, 0x00, 0x08,
	})
	if op != OpPutGet {
		t.Errorf("opcode %02x", op)
	}
	// The bypass field is in the layout, marked, so a Read Input Fields
	// answer stays in step; the Write field after it is found by address.
	if len(lay.inputs) != 2 || !lay.inputs[0].bypass ||
		lay.inputs[0].addr != 1 || lay.inputs[1].bypass ||
		lay.byAddr[11] != 1 {
		t.Errorf("layout %+v", lay)
	}

	// Hidden picks the non-display attribute; the values map sets the
	// content of a named bypass field.
	s = Screen{{Row: 1, Col: 0, Bypass: true, Hidden: true, Name: "pw",
		Length: 2, Content: "ab"}}
	data, _, _ = mustBuild(t, s, map[string]string{"pw": "xy"},
		ScreenOpts{NoClear: true, NoResponse: true})
	hexEq(t, data, []byte{0x04, 0x11, 0x00, 0x08,
		0x11, 0x02, 0x01, 0x1d, 0x60, 0x00, 0x27, 0x00, 0x02, 0xa7, 0xa8})
}

func TestBypassValidation(t *testing.T) {
	for _, f := range []Field{
		{Row: 0, Col: 0, Bypass: true, Length: 3, Mandatory: true},
		{Row: 0, Col: 0, Bypass: true, Write: true, Length: 3,
			MandatoryFill: true},
	} {
		_, _, _, err := buildScreen(Screen{f}, nil, ScreenOpts{},
			defaultCodepage)
		if err == nil || !strings.Contains(err.Error(), "Bypass") {
			t.Errorf("%+v: got %v", f, err)
		}
	}
	// Bypass fields count as input fields for the overlap rules.
	_, _, _, err := buildScreen(Screen{
		{Row: 0, Col: 0, Bypass: true, Length: 10},
		{Row: 0, Col: 5, Write: true, Name: "x"},
	}, nil, ScreenOpts{}, defaultCodepage)
	if err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Errorf("overlap: %v", err)
	}
	// PositionOnly and AttributeOnly turn Bypass off, as they turn off
	// Write: no SF order at all.
	for _, f := range []Field{
		{Row: 0, Col: 0, Bypass: true, PositionOnly: true, Content: "a"},
		{Row: 0, Col: 0, Bypass: true, AttributeOnly: true, Content: "a"},
	} {
		data, _, lay := mustBuild(t, Screen{f}, nil, ScreenOpts{})
		if bytes.IndexByte(data, OrderSF) >= 0 || len(lay.inputs) != 0 {
			t.Errorf("%+v: % x", f, data)
		}
	}
}

// bypassScreen has a bypass field between two Write fields.
var bypassScreen = Screen{
	{Row: 0, Col: 0, Content: "Name"},
	{Row: 0, Col: 5, Write: true, Name: "name", Length: 8},
	{Row: 1, Col: 0, Content: "Acct"},
	{Row: 1, Col: 5, Bypass: true, Name: "acct", Length: 5,
		Content: "12345", Highlighting: Underscore},
	{Row: 2, Col: 0, Content: "Qty"},
	{Row: 2, Col: 5, Write: true, Name: "qty", Length: 4},
}

func TestParseBypass(t *testing.T) {
	lay := testLayout(t, bypassScreen)

	// Read MDT format: a terminal that sends the bypass field anyway
	// (its MDT should be off) doesn't get it into Values.
	d := []byte{0x01, 0x07, 0xf1,
		0x11, 0x01, 0x07}
	d = append(d, enc("bob")...)
	d = append(d, 0x11, 0x02, 0x07)
	d = append(d, enc("99999")...)
	d = append(d, 0x11, 0x03, 0x07)
	d = append(d, enc("3")...)
	resp, ok, err := parseResponse(Record{Opcode: OpPutGet, Data: d}, lay,
		defaultCodepage)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(resp.Values) != 2 || resp.Values["name"] != "bob" ||
		resp.Values["qty"] != "3" {
		t.Errorf("read MDT: %+v", resp.Values)
	}

	// Read Input format: every field at full length, bypass included. Its
	// five bytes are skipped and qty still lines up.
	d = []byte{0x01, 0x01, 0xf1}
	d = append(d, enc("bob     12345   3")...)
	resp, _, _ = parseResponse(Record{Opcode: OpPutGet, Data: d}, lay,
		defaultCodepage)
	if len(resp.Values) != 2 || resp.Values["name"] != "bob" ||
		resp.Values["qty"] != "3" {
		t.Errorf("read input: %+v", resp.Values)
	}
}

// End to end: the terminal gets the bypass FFW, refuses typing into the
// field (0005), Field Advance skips it, and neither Read MDT Fields nor
// Read Immediate return it, while the fields after it come back right.
func TestBypassEndToEnd(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, bypassScreen, nil,
		ScreenOpts{CursorRow: 0, CursorCol: 6})
	waitInput(t, term)
	checkScreen(t, term)
	rowHas(t, term, 1, "Acct 12345")

	fields := term.Fields()
	if len(fields) != 3 {
		t.Fatalf("fields %+v", fields)
	}
	if f := fields[1]; f.Row != 1 || f.Col != 6 || f.FFW1 != 0x60 ||
		f.MDT || f.Attr != 0x24 {
		t.Errorf("bypass field %+v", f)
	}
	if !fields[0].MDT || !fields[2].MDT {
		t.Errorf("Write fields lost their MDT: %+v", fields)
	}

	// Typing into it is operator error 0005 and changes nothing.
	err := term.TypeAt(1, 6, "666")
	if !errors.Is(err, fake5250.ErrProtected) ||
		!errors.Is(err, fake5250.ErrOperator) || term.ErrorCode() != 5 {
		t.Fatalf("typing into the bypass field: %v, code %d", err,
			term.ErrorCode())
	}
	if err := term.EraseEOF(); !errors.Is(err, fake5250.ErrLocked) {
		t.Errorf("Erase EOF in error state: %v", err)
	}
	term.Reset()
	if err := term.EraseEOF(); !errors.Is(err, fake5250.ErrProtected) {
		t.Errorf("Erase EOF in the bypass field: %v", err)
	}
	term.Reset()
	rowHas(t, term, 1, "Acct 12345")
	if f := term.Fields()[1]; f.MDT {
		t.Errorf("refused keys set the MDT: %+v", f)
	}

	// Field Advance goes from name straight to qty.
	if err := term.TypeAt(0, 6, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := term.FieldAdvance(); err != nil {
		t.Fatal(err)
	}
	if r, c := term.Cursor(); r != 2 || c != 6 {
		t.Errorf("Field Advance went to %d,%d, want 2,6", r, c)
	}
	if err := term.Type("7"); err != nil {
		t.Fatal(err)
	}

	// Read Immediate sends every field, the bypass one in the middle. A
	// read deadline ends the waiting call first; the read stays queued.
	conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	select {
	case r := <-ch:
		if !errors.Is(r.err, os.ErrDeadlineExceeded) {
			t.Fatalf("waiting call: %+v %v", r.resp, r.err)
		}
	case <-time.After(waitTime):
		t.Fatal("the deadline didn't end the waiting call")
	}
	conn.SetReadDeadline(time.Time{})
	resp, err := ReadImmediate(conn, bypassScreen, ScreenOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Values) != 2 || resp.Values["name"] != "bob" ||
		resp.Values["qty"] != "7" {
		t.Errorf("read immediate: %+v", resp.Values)
	}

	ch = make(chan showResult, 1)
	go func() {
		r, err := WaitResponse(conn, bypassScreen, ScreenOpts{})
		ch <- showResult{r, err}
	}()
	waitInput(t, term)
	if err := term.PressAID(byte(AIDEnter)); err != nil {
		t.Fatal(err)
	}
	resp = waitResult(t, ch)
	if len(resp.Values) != 2 || resp.Values["name"] != "bob" ||
		resp.Values["qty"] != "7" {
		t.Errorf("read MDT: %+v", resp.Values)
	}
}

// A NoClear screen can turn a Write field into a bypass field and back:
// the redefinition replaces the FFW, so the field is protected and drops
// out of the answer, then accepts input again.
func TestBypassRedefine(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{{Row: 3, Col: 0, Write: true, Name: "f", Length: 6}}
	if _, err := ShowScreenOpts(s, nil, conn,
		ScreenOpts{NoResponse: true}); err != nil {
		t.Fatal(err)
	}
	locked := Screen{{Row: 3, Col: 0, Bypass: true, Name: "f", Length: 6,
		Content: "frozen"}}
	ch := showAsync(conn, locked, nil, ScreenOpts{NoClear: true})
	waitInput(t, term)
	checkScreen(t, term)
	if f := term.Fields(); len(f) != 1 || f[0].FFW1 != 0x60 || f[0].MDT {
		t.Fatalf("fields %+v", f)
	}
	if err := term.TypeAt(3, 1, "x"); !errors.Is(err,
		fake5250.ErrProtected) {
		t.Fatalf("typing: %v", err)
	}
	term.Reset()
	term.PressAID(byte(AIDEnter))
	if r := waitResult(t, ch); len(r.Values) != 0 {
		t.Errorf("bypass field returned: %+v", r.Values)
	}

	ch = showAsync(conn, s, nil, ScreenOpts{NoClear: true})
	waitInput(t, term)
	if err := term.TypeAt(3, 1, "thawed"); err != nil {
		t.Fatal(err)
	}
	term.PressAID(byte(AIDEnter))
	if r := waitResult(t, ch); r.Values["f"] != "thawed" {
		t.Errorf("%+v", r.Values)
	}
}
