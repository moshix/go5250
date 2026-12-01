package go5250

import (
	"bytes"
	"testing"

	"github.com/moshix/go5250/internal/fake5250"
)

func TestMoveCursorGolden(t *testing.T) {
	s := Screen{{Row: 5, Col: 30, Color: Yellow, Intense: true,
		Content: "12:00:00"}}
	data, op, _ := mustBuild(t, s, nil, ScreenOpts{NoClear: true,
		NoResponse: true, MoveCursor: true, CursorRow: 7, CursorCol: 12})
	// CC1 20 locks (and resets nothing else), CC2 08 unlocks after the
	// orders, which moves the cursor to the IC position.
	hexEq(t, data, []byte{0x04, 0x11, 0x20, 0x08, 0x11, 0x06, 0x1f, 0x32,
		0xf1, 0xf2, 0x7a, 0xf0, 0xf0, 0x7a, 0xf0, 0xf0, 0x20,
		0x13, 0x08, 0x0d})
	if op != OpOutputOnly {
		t.Errorf("opcode %02x", op)
	}

	// No fields at all: just the cursor. Out of range becomes 0,0.
	data, _, _ = mustBuild(t, nil, nil, ScreenOpts{NoClear: true,
		NoResponse: true, MoveCursor: true, CursorRow: 24, CursorCol: -1})
	hexEq(t, data, []byte{0x04, 0x11, 0x20, 0x08, 0x13, 0x01, 0x01})

	// With a response wanted the read follows, as usual.
	data, op, _ = mustBuild(t, nil, nil, ScreenOpts{NoClear: true,
		MoveCursor: true, CursorRow: 1, CursorCol: 2})
	hexEq(t, data, []byte{0x04, 0x11, 0x20, 0x08, 0x13, 0x02, 0x03,
		0x04, 0x52, 0x00, 0x08})
	if op != OpPutGet {
		t.Errorf("opcode %02x", op)
	}

	// An input field definition: the IC follows the fields.
	s = Screen{{Row: 2, Col: 0, Write: true, Name: "a", Length: 3}}
	data, _, _ = mustBuild(t, s, nil, ScreenOpts{NoClear: true,
		NoResponse: true, MoveCursor: true, CursorRow: 2, CursorCol: 2})
	hexEq(t, data, []byte{0x04, 0x11, 0x20, 0x08,
		0x11, 0x03, 0x01, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x03,
		0x13, 0x03, 0x03})

	// A full screen always places the cursor; MoveCursor changes nothing.
	s = Screen{{Row: 0, Col: 0, Write: true, Name: "a", Length: 3}}
	opts := ScreenOpts{CursorRow: 0, CursorCol: 1}
	plain, _, _ := mustBuild(t, s, nil, opts)
	opts.MoveCursor = true
	moved, _, _ := mustBuild(t, s, nil, opts)
	if !bytes.Equal(plain, moved) {
		t.Errorf("full screen changed:\n% x\n% x", plain, moved)
	}
}

// moveScreen has two input fields for the cursor to move between.
var moveScreen = Screen{
	{Row: 4, Col: 0, Content: "From"},
	{Row: 4, Col: 5, Write: true, Name: "from", Length: 10},
	{Row: 5, Col: 0, Content: "To"},
	{Row: 5, Col: 5, Write: true, Name: "to", Length: 10},
	{Row: 10, Col: 0, Name: "status", Content: "ready"},
}

// The point of MoveCursor: while a read is pending and the operator is
// halfway through a field, an update moves the cursor. The keyboard stays
// usable, the read stays queued, the half-typed field keeps its text and
// MDT, and the next Enter returns everything with the original read.
func TestMoveCursorDuringRead(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, moveScreen, nil,
		ScreenOpts{CursorRow: 4, CursorCol: 6})
	waitInput(t, term)
	if err := term.TypeAt(4, 6, "hal"); err != nil {
		t.Fatal(err)
	}

	update := func(row, col int, status string) {
		t.Helper()
		before := term.Records()
		_, err := ShowScreenOpts(Screen{{Row: 10, Col: 0,
			Content: status}}, nil, conn, ScreenOpts{NoClear: true,
			NoResponse: true, MoveCursor: true, CursorRow: row,
			CursorCol: col})
		if err != nil {
			t.Fatal(err)
		}
		term.Wait(waitTime, func() bool { return term.Records() > before })
		if r, c := term.Cursor(); r != row || c != col {
			t.Fatalf("cursor at %d,%d, want %d,%d", r, c, row, col)
		}
		if term.ReadPending() != 0x52 || term.KeyboardLocked() {
			t.Fatalf("read %02x, locked %v after the update",
				term.ReadPending(), term.KeyboardLocked())
		}
		rowHas(t, term, 10, status)
	}

	update(5, 6, "type the destination")
	rowHas(t, term, 4, "From hal")
	if f := term.Fields(); !f[0].MDT || !f[1].MDT {
		t.Errorf("MDTs reset: %+v", f)
	}
	if err := term.Type("there"); err != nil {
		t.Fatal(err)
	}

	// Back to the end of the half-typed field to finish it.
	update(4, 9, "finish the first one")
	if err := term.Type("f"); err != nil {
		t.Fatal(err)
	}
	checkScreen(t, term)
	select {
	case r := <-ch:
		t.Fatalf("reader returned early: %+v", r)
	default:
	}

	if err := term.PressAID(byte(AIDEnter)); err != nil {
		t.Fatal(err)
	}
	resp := waitResult(t, ch)
	if resp.Values["from"] != "half" || resp.Values["to"] != "there" {
		t.Errorf("values %+v", resp.Values)
	}
	if resp.Row != 4 || resp.Col != 10 {
		t.Errorf("cursor in response %d,%d", resp.Row, resp.Col)
	}
}

// Why MoveCursor locks first: by the manual, which the fake follows, an
// IC with only a CC2 unlock doesn't move the cursor of an unlocked
// keyboard, since the unlock is ignored.
func TestUnlockAloneKeepsCursor(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, moveScreen, nil,
		ScreenOpts{CursorRow: 4, CursorCol: 6})
	waitInput(t, term)
	before := term.Records()
	var b Builder
	b.WriteToDisplay(CC1None, CC2Unlock).IC(5, 6)
	if err := SendRecord(conn, OpOutputOnly, b.Bytes()); err != nil {
		t.Fatal(err)
	}
	term.Wait(waitTime, func() bool { return term.Records() > before })
	if r, c := term.Cursor(); r != 4 || c != 6 {
		t.Errorf("cursor moved to %d,%d", r, c)
	}
	term.PressAID(byte(AIDEnter))
	waitResult(t, ch)
}
