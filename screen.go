// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
)

// Field is a field on the 5250 screen. The go3270 fields keep their
// meaning; the ones after KeepSpaces are 5250 additions.
type Field struct {
	// Row is the 0-based row of the field's attribute cell: 0-23 on the
	// standard screen, 0-26 on the 27x132 screen.
	Row int

	// Col is the 0-based column of the field's attribute cell: 0-79, or
	// 0-131 on the 27x132 screen. The field's text starts one column to
	// the right, in Col+1, as in go3270.
	Col int

	// Content is the text to display (the initial value for Write fields).
	// It is cut off at the end of an input field, and for other fields
	// before the next field's position (or the end of the screen), never in
	// the middle of a DBCS character.
	Content string

	// PositionOnly writes Content at Row/Col without an attribute. Only
	// Row, Col, Content and Name apply.
	PositionOnly bool

	// Write makes this an input field the operator can type into.
	Write bool

	// Autoskip is accepted for go3270 compatibility and ignored: on a 5250
	// the cursor never stops in output fields anyway.
	Autoskip bool

	// Intense shows the field in high intensity (white on colour
	// displays). See fieldAttribute for how it combines with Color.
	Intense bool

	// Hidden makes the field non-display, e.g. for a password.
	Hidden bool

	// NumericOnly makes an input field numeric only: digits, + - , . and
	// space. Always validate on the host as well.
	NumericOnly bool

	// Color is the field colour. 5250 colours and highlights are not
	// independent; see fieldAttribute for the mapping.
	Color Color

	// Highlighting is the highlight mode.
	Highlighting Highlight

	// AttributeOnly writes just an attribute byte at Row/Col with Color and
	// Highlighting (Write, Intense, Hidden etc. are ignored), followed by
	// Content. Unlike go3270, where this uses a character attribute that
	// takes no space, a 5250 has no such thing: the attribute occupies the
	// cell at Row/Col and Content starts at Col+1. It still doesn't create
	// an input field.
	//
	// The attribute stays in effect up to the next attribute byte on the
	// screen, not just for Content: no ending attribute is written, so
	// following PositionOnly text gets the same look. Ordinary output
	// fields, in contrast, end their colour or highlight right after their
	// text when there is a free cell before the next field.
	AttributeOnly bool

	// Name identifies the field in the values map and in Response.Values.
	// Every Write field needs a unique name.
	Name string

	// KeepSpaces stops leading and trailing blanks from being trimmed from
	// the value returned for this field.
	KeepSpaces bool

	// Length is the number of data cells of a Write field. When 0 the field
	// extends up to the next field's attribute cell, or to the second to
	// last cell of the screen if no field follows. The terminal writes a
	// normal attribute in the cell after the field; when the next item is
	// PositionOnly (text without an attribute) the field ends one cell
	// earlier so that attribute isn't overwritten, and an explicit Length
	// that would put it under such text is an error.
	Length int

	// Mandatory (mandatory enter) keeps the operator from pressing Enter
	// before typing something into the field.
	Mandatory bool

	// MandatoryFill requires the field to be filled completely once the
	// operator starts typing into it.
	MandatoryFill bool

	// RightAdjust right-adjusts the value with blank fill on Field Exit.
	RightAdjust bool

	// ZeroFill right-adjusts the value with zero fill on Field Exit.
	ZeroFill bool

	// Uppercase (monocase) turns typed letters into capitals.
	Uppercase bool

	// FieldExit requires the operator to leave the field with a Field Exit
	// key rather than just typing past its end.
	FieldExit bool

	// AutoEnter sends Enter automatically when the field is exited.
	AutoEnter bool

	// Dup enables the Dup key in the field.
	Dup bool

	// Signed makes a signed numeric field. Its last cell holds the sign and
	// is not part of the value; a negative value is returned with a
	// leading '-'. Needs a Length (or room) of at least 2 cells. Content
	// (or the values map entry) is shown the way the terminal formats such
	// a field: digits right-adjusted, '-' or blank in the sign cell, so a
	// returned value such as "-42" can be shown again unchanged.
	Signed bool

	// DigitsOnly allows only the digits 0-9.
	DigitsOnly bool

	// DBCS selects the ideographic (double-byte) entry type of a Write
	// field on a DBCS code page; see DBCSType. It has no effect, and no
	// field control word is sent, when the code page is single-byte. On a
	// DBCS page, an explicit type on a numeric field (NumericOnly,
	// DigitsOnly, Signed) is an error.
	DBCS DBCSType

	// Bypass makes a protected input field. The field goes into the
	// terminal's format table like a Write field, but its field format
	// word has the bypass bit set and the MDT bit clear (GA21-9247, field
	// format word byte 1 bits 2 and 4). The terminal accepts no data in
	// it: a data key there is operator error 0005. Field Advance and
	// Field Backspace skip it, and so does the default cursor position
	// (the first non-bypass field) when there is no IC position. Only
	// the cursor movement keys, or a CursorRow/CursorCol pointing into
	// it, put the cursor there, and typing is still refused. Its MDT
	// stays off, so Read MDT Fields doesn't send it. It never appears in
	// Response.Values, even when a terminal sends it anyway (Read Input
	// Fields and Read Immediate send every input field).
	//
	// Bypass implies Write: the field is the same with or without Write.
	// PositionOnly and AttributeOnly turn it off, as they turn off Write.
	// Length, Content and the values map work as for a Write field. The
	// field needs no Name, but a named one can get its text from the
	// values map. Color, Highlighting, Intense and Hidden pick the
	// attribute exactly as for a Write field, so an Underscore bypass
	// field looks like an input line that can't be typed into, and a
	// Hidden one keeps its content invisible. The terminal ends the
	// field with a normal attribute, as for any input field. Mandatory
	// and MandatoryFill could never be satisfied and are an error. The
	// other entry options (Uppercase, AutoEnter, RightAdjust, ...) are
	// sent but have no effect.
	//
	// Because it is a format table entry, a later NoClear screen can
	// redefine it at the same position as an ordinary Write field, or
	// turn a Write field into a bypass field (see ScreenOpts.NoClear).
	// Don't do that while another goroutine waits for a read on the old
	// fields (see ShowScreenOpts).
	Bypass bool
}

// inputDef reports whether a field is sent as an input field definition
// (an SF order with a field format word): a Write or Bypass field that
// isn't PositionOnly or AttributeOnly.
func inputDef(f *Field) bool {
	return (f.Write || f.Bypass) && !f.PositionOnly && !f.AttributeOnly
}

// DBCSType is the ideographic entry type of an input field on a DBCS
// display (5555 and DBCS emulators). It is sent as an ideographic field
// control word after the field format word; the values are the ones
// tn5250 (lib5250) and the emulators derived from it recognise.
type DBCSType uint8

const (
	// DBCSDefault picks DBCSOpen for alphanumeric Write fields when the
	// screen's code page is DBCS, and nothing otherwise. Open is the type
	// that takes what the library itself writes and reads: mixed text, any
	// combination of single-byte characters and SO ... SI shifted
	// double-byte runs, so a value shown with Content or the values map
	// can be edited and comes back the same way.
	DBCSDefault DBCSType = iota

	// DBCSNone sends no ideographic field control word: an ordinary
	// single-byte field, even on a DBCS code page.
	DBCSNone

	// DBCSOnly (FCW 8200) accepts double-byte characters only.
	DBCSOnly

	// DBCSEither (FCW 8240) accepts either single-byte or double-byte
	// characters, but not both in the same field.
	DBCSEither

	// DBCSOpen (FCW 8280) accepts single-byte and double-byte characters
	// mixed, the double-byte runs shifted with SO/SI.
	DBCSOpen
)

// Ideographic field control words.
const (
	fcwIdeoOnly   uint16 = 0x8200
	fcwIdeoEither uint16 = 0x8240
	fcwIdeoOpen   uint16 = 0x8280
)

// ideographicFCW returns the field control words for a Write field's
// DBCS type, or nil.
func ideographicFCW(f *Field, cp Codepage) []uint16 {
	if !isDBCS(cp) {
		return nil
	}
	switch f.DBCS {
	case DBCSOnly:
		return []uint16{fcwIdeoOnly}
	case DBCSEither:
		return []uint16{fcwIdeoEither}
	case DBCSOpen:
		return []uint16{fcwIdeoOpen}
	case DBCSDefault:
		if !isNumericField(f) {
			return []uint16{fcwIdeoOpen}
		}
	}
	return nil
}

// checkDBCSTypes rejects an explicit DBCS entry type on a numeric Write
// field. It only matters on a DBCS code page; on a single-byte page the
// DBCS setting is ignored, as Field.DBCS documents.
func checkDBCSTypes(items []placed, cp Codepage) error {
	if !isDBCS(cp) {
		return nil
	}
	for _, it := range items {
		if f := it.f; it.isInput() && f.DBCS > DBCSNone &&
			isNumericField(f) {
			return fmt.Errorf("go5250: %s: a numeric field can't have a "+
				"DBCS entry type", fieldDesc(f))
		}
	}
	return nil
}

// isNumericField reports whether a Write field has one of the numeric
// shift types, which can't hold ideographic data.
func isNumericField(f *Field) bool {
	return f.Signed || f.DigitsOnly || f.NumericOnly
}

// Screen is the list of fields making up one screen. The fields can be
// listed in any order; they are sent sorted by position.
type Screen []Field

// ScreenOpts are the options for ShowScreenOpts. They have the same meaning
// as in go3270.
type ScreenOpts struct {
	// AltScreen, when non-nil, selects the terminal's large screen size
	// (27x132 on wide models; still 24x80 on the others). When nil the
	// screen is 24x80. Switching sizes requires NoClear to be false.
	AltScreen DevInfo

	// Codepage translates text; nil uses the global default (CP037 unless
	// changed with SetCodepage). Pass DevInfo.Codepage() here.
	Codepage Codepage

	// NoResponse sends the screen and returns immediately with an empty
	// Response.
	NoResponse bool

	// NoClear writes the fields over the current screen instead of
	// clearing it first. Without Write fields this is a pure update: the
	// keyboard, the cursor, anything typed into input fields and a read
	// still waiting in another goroutine are all left alone, which is what
	// makes live updates (a clock, a status line) work while a
	// ShowScreenOpts call is blocked elsewhere.
	//
	// Write and Bypass fields in a NoClear screen are sent as field
	// definitions. The terminal requires those to either redefine an
	// existing field at the same position or come after every existing
	// field. Defining fields locks the keyboard, so the update then also
	// unlocks it, and the cursor may move to the first input field.
	NoClear bool

	// CursorRow and CursorCol place the cursor (0-based) when NoClear is
	// false, or with MoveCursor. Out of range values become 0.
	CursorRow int
	CursorCol int

	// MoveCursor makes a NoClear screen place the cursor at CursorRow and
	// CursorCol too; without it a NoClear screen leaves the cursor alone.
	// It is meant for NoClear, NoResponse updates sent while another
	// goroutine waits for a read: the cursor moves, and the keyboard is
	// unlocked afterwards, whatever the operator has typed stays with its
	// MDT set, and the pending Read MDT Fields answers the next AID key
	// with that input as usual.
	//
	// The update is a Write To Display with CC1 0x20 (lock the keyboard
	// and reset a pending AID, nothing else: no MDT is reset and no field
	// nulled), an Insert Cursor order after the fields and CC2 0x08
	// (unlock). Per GA21-9247 (Insert Cursor order, p.143; Write to
	// Display results; display control characters, p.90) an IC in a WTD
	// only records the position, which the cursor goes to when the
	// command unlocks the keyboard, and a CC2 unlock is ignored while the
	// keyboard is already unlocked. The CC1 lock makes that unlock real,
	// so the cursor moves. Neither control character touches the queued
	// read: only Clear Unit, another read or the answer to it end that.
	// The position also becomes the home position for the Home key, as
	// the IC of a full screen does.
	//
	// tn5250 and the clients built on its lib5250 (web5250) move the
	// cursor on every CC2 unlock, with or without the lock, so they do the
	// same. Caveats: a real display may refuse a keystroke made in the
	// instant the record is processed, while the keyboard is locked
	// (emulators process the record in one go). If the operator pressed
	// an AID key just before the update arrived, the update unlocks the
	// keyboard although that read has already been answered, until the
	// waiting goroutine sends its next screen. An emulator that ignored
	// the CC1 lock but followed the manual's CC2 rule would leave the
	// cursor where it is; nothing else would change.
	//
	// When the NoClear screen defines input fields, which lock the
	// keyboard anyway, MoveCursor puts the cursor at CursorRow/CursorCol
	// instead of the default position. It has no effect without NoClear:
	// a full screen always places the cursor.
	MoveCursor bool

	// NoDataKeys lists function keys (AIDPF1-AIDPF24) that return only the
	// cursor position and the AID, without field data. They go into the
	// PF key mask of the screen's Start of Header order (GA21-9247). The
	// mask only suppresses the data: the display still runs its own field
	// checks before sending the key. Since every Write field is sent with
	// its MDT set, the master MDT is on, and a display that implements the
	// mandatory enter check refuses any of these keys while a Mandatory
	// field hasn't been keyed into (error 0007), just as it refuses Enter;
	// leaving a MandatoryFill field the operator has started but not
	// filled is refused too (0014). The Response has an empty Values map.
	// Any other AID is an error. The mask belongs to the screen's format,
	// so it is only sent with full screens; a NoClear update keeps the
	// mask of the screen it updates.
	NoDataKeys []AID

	// SendLock, if non-nil, is a lock the caller holds when it calls
	// ShowScreenOpts, typically a sync.Mutex that orders this screen with
	// the NoClear updates other goroutines send. ShowScreenOpts never
	// calls Lock; it calls Unlock exactly once, on every path:
	//
	//   - when the screen has been sent: right after the record is
	//     written and the library has noted the read it starts, before
	//     PostSendCallback and before waiting for the response (or
	//     returning, with NoResponse);
	//   - when the write fails: before returning the write error;
	//   - when the screen can't be built (a field definition error or a
	//     bad NoDataKeys entry): before returning that error, with nothing
	//     sent;
	//   - when a panic unwinds through ShowScreenOpts.
	//
	// So the lock is held for the send but never while waiting for the
	// operator, and the caller must not unlock it itself. It is the typed
	// replacement for unlocking from PostSendCallback; when both are set,
	// the lock is released first. HandleScreenOpts locks it again before
	// each redraw (see there). WaitResponse and ReadImmediate don't use
	// it.
	SendLock sync.Locker

	// PostSendCallback, if non-nil, is called with CallbackData after the
	// screen has been sent and before waiting for the response. If it
	// returns an error, ShowScreenOpts returns that error. SendLock is the
	// simpler way to release a lock at this point.
	PostSendCallback func(any) error

	// CallbackData is passed to PostSendCallback.
	CallbackData any
}

// maxInputFields caps the number of input fields per screen. GA21-9247
// gives 127 as the format table limit for a screen without FCWs and
// without an SOH order; with them the real limit depends on the device
// (tn5250 has none). The library always sends SOH and sometimes FCWs, so
// 127 is a conservative cap that every display can take, not the exact
// limit of any particular one.
const maxInputFields = 127

// inputField describes one input field of a sent screen, for parsing the
// terminal's answer.
type inputField struct {
	name       string
	addr       int // address of the first data cell (row*cols + col)
	length     int // data cells
	signed     bool
	numeric    bool // a negative zone may come back on the last digit
	keepSpaces bool
	// bypass fields are protected: their data is skipped, never returned
	// in Response.Values. They stay in the layout because Read Input
	// Fields and Read Immediate send every input field without addresses,
	// so the positions of the fields after them depend on them.
	bypass bool
}

// layout is what the response parser needs to know about a screen.
type layout struct {
	rows, cols int
	inputs     []inputField // in screen order
	byAddr     map[int]int  // first data cell address -> index in inputs
}

// placed is a field with its resolved address and text.
type placed struct {
	f       *Field
	addr    int
	content string
	length  int // data cells, Write fields only
	room    int // cells the text may occupy
	next    int // address of the next item with a higher address, or cells
}

func (p placed) isInput() bool { return inputDef(p.f) }

// screenDims returns the screen size selected by opts.
func screenDims(dev DevInfo) (rows, cols int) {
	if dev == nil {
		return 24, 80
	}
	return dev.altDimensions()
}

// fieldDesc names a field in error messages.
func fieldDesc(f *Field) string {
	if f.Name != "" {
		return fmt.Sprintf("field %q (row %d col %d)", f.Name, f.Row, f.Col)
	}
	return fmt.Sprintf("field at row %d col %d", f.Row, f.Col)
}

// placeFields resolves positions, values and input field lengths and
// checks the rules a 5250 enforces on field definitions. Fields outside the
// screen are skipped (as go3270 does); broken input field definitions are
// reported as errors, since the terminal would reject the whole screen.
func placeFields(screen Screen, values map[string]string, rows,
	cols int) ([]placed, error) {

	cells := rows * cols
	items := make([]placed, 0, len(screen))
	for i := range screen {
		f := &screen[i]
		if f.Row < 0 || f.Row >= rows || f.Col < 0 || f.Col >= cols {
			if tracing() {
				debug(fieldDesc(f) + " is outside the screen, skipped")
			}
			continue
		}
		content := f.Content
		if f.Name != "" {
			if v, ok := values[f.Name]; ok {
				content = v
			}
		}
		items = append(items, placed{f: f, addr: f.Row*cols + f.Col,
			content: content})
	}

	// The terminal requires input fields in ascending address order, and
	// sending everything in screen order also makes later fields win over
	// earlier ones consistently. Stable, so fields at the same address keep
	// the caller's order.
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].addr < items[j].addr
	})

	inputs := 0
	for i := range items {
		it := &items[i]
		if !it.isInput() {
			continue
		}
		f := it.f
		inputs++
		if inputs > maxInputFields {
			return nil, fmt.Errorf("go5250: more than %d input fields",
				maxInputFields)
		}
		if f.DBCS > DBCSOpen {
			return nil, fmt.Errorf("go5250: %s has an unknown DBCS type "+
				"%d", fieldDesc(f), f.DBCS)
		}
		if err := checkFFWOptions(f); err != nil {
			return nil, err
		}

		// Field length. The attribute sits at addr and the data starts in
		// the next cell. The terminal writes a 0x20 attribute in the cell
		// after the last data cell, which is harmless when the next field's
		// attribute goes exactly there (it is rewritten right after) but
		// would corrupt anything already drawn if the field reached into
		// the next field.
		start := it.addr + 1
		if start >= cells {
			return nil, fmt.Errorf("go5250: %s has no room for data "+
				"before the end of the screen", fieldDesc(f))
		}
		if i > 0 && items[i-1].addr == it.addr {
			return nil, fmt.Errorf("go5250: %s and %s are at the same "+
				"position", fieldDesc(items[i-1].f), fieldDesc(f))
		}
		next := -1 // address of the next field's attribute, if any
		if i+1 < len(items) {
			next = items[i+1].addr
			if next == it.addr {
				return nil, fmt.Errorf("go5250: %s and %s are at the same "+
					"position", fieldDesc(f), fieldDesc(items[i+1].f))
			}
		}
		length := f.Length
		switch {
		case length < 0:
			return nil, fmt.Errorf("go5250: %s has negative Length %d",
				fieldDesc(f), length)
		case length == 0 && next >= 0 && items[i+1].f.PositionOnly:
			// PositionOnly text has no attribute of its own and would
			// overwrite the terminal's ending attribute in the cell at
			// next, leaving the field's underline or colour running on
			// through that text. End the field a cell earlier so the
			// ending attribute stays in front of it.
			length = next - start - 1
		case length == 0 && next >= 0:
			length = next - start
		case length == 0:
			// Stop one cell short of the end so the ending attribute
			// stays on the screen instead of wrapping to row 0 col 0.
			length = cells - 1 - start
		}
		minLen := 1
		if f.Signed {
			minLen = 2
		}
		if length < minLen {
			return nil, fmt.Errorf("go5250: %s needs at least %d data "+
				"cells, has %d", fieldDesc(f), minLen, length)
		}
		if start+length > cells {
			return nil, fmt.Errorf("go5250: %s (length %d) runs past the "+
				"end of the screen", fieldDesc(f), length)
		}
		if next >= 0 && start+length > next {
			return nil, fmt.Errorf("go5250: %s (length %d) overlaps %s",
				fieldDesc(f), length, fieldDesc(items[i+1].f))
		}
		if next >= 0 && start+length == next && items[i+1].f.PositionOnly {
			return nil, fmt.Errorf("go5250: %s (length %d) ends right "+
				"before %s, whose text would overwrite the field's "+
				"ending attribute", fieldDesc(f), length,
				fieldDesc(items[i+1].f))
		}
		// A field ending in the very last cell would make the terminal put
		// its ending attribute at row 0 col 0, on top of whatever is there.
		if start+length == cells {
			return nil, fmt.Errorf("go5250: %s (length %d) ends in the "+
				"last screen cell; the terminal's ending attribute would "+
				"wrap to row 0 col 0", fieldDesc(f), length)
		}
		it.length = length
	}

	// How much text each item may write. Text never runs into the next
	// item (the next one with a higher address), the same way input field
	// data is limited to the field: otherwise a long label would spill
	// into a later input field's cells, which an SF does not clear, and
	// come back as that field's value.
	for i := range items {
		it := &items[i]
		next := cells
		for j := i + 1; j < len(items); j++ {
			if items[j].addr > it.addr {
				next = items[j].addr
				break
			}
		}
		it.next = next
		switch {
		case it.f.PositionOnly:
			it.room = next - it.addr
		case it.isInput():
			it.room = it.length
		default:
			it.room = next - it.addr - 1 // minus the attribute cell
		}
	}
	return items, nil
}

// checkFFWOptions rejects combinations the field format word can't encode,
// and mandatory options on a bypass field, which nobody could satisfy.
func checkFFWOptions(f *Field) error {
	if f.Bypass && (f.Mandatory || f.MandatoryFill) {
		return fmt.Errorf("go5250: %s: a Bypass field can't be Mandatory "+
			"or MandatoryFill", fieldDesc(f))
	}
	n := 0
	for _, b := range []bool{f.RightAdjust, f.ZeroFill, f.MandatoryFill} {
		if b {
			n++
		}
	}
	if n > 1 {
		return fmt.Errorf("go5250: %s: RightAdjust, ZeroFill and "+
			"MandatoryFill are mutually exclusive", fieldDesc(f))
	}
	return nil
}

// fieldFFW computes the two field format word bytes for an input field.
// MDT is always set on Write fields, so every one of them comes back with
// the next Read MDT Fields whether the operator changed it or not (go3270
// does the same with its MDT bit). A Bypass field gets the bypass bit
// instead and no MDT: it can't be modified, and without the MDT Read MDT
// Fields leaves it out.
func fieldFFW(f *Field) (byte, byte) {
	b1 := FFW1Base | FFW1MDT
	if f.Bypass {
		b1 = FFW1Base | FFW1Bypass
	}
	if f.Dup {
		b1 |= FFW1Dup
	}
	switch {
	case f.Signed:
		b1 |= FFWSignedNumeric
	case f.DigitsOnly:
		b1 |= FFWDigitsOnly
	case f.NumericOnly:
		b1 |= FFWNumericOnly
	default:
		b1 |= FFWAlphaShift
	}

	var b2 byte
	if f.AutoEnter {
		b2 |= FFW2AutoEnter
	}
	if f.FieldExit {
		b2 |= FFW2FieldExit
	}
	if f.Uppercase {
		b2 |= FFW2Monocase
	}
	if f.Mandatory {
		b2 |= FFW2MandatoryEnter
	}
	switch {
	case f.ZeroFill:
		b2 |= FFW2RightZeroFill
	case f.RightAdjust:
		b2 |= FFW2RightBlankFill
	case f.MandatoryFill:
		b2 |= FFW2MandatoryFill
	}
	return b1, b2
}

// buildFields appends the orders and data for the placed fields to b and
// returns the layout of the input fields.
func buildFields(b *Builder, items []placed, rows, cols int,
	cp Codepage) *layout {

	lay := &layout{rows: rows, cols: cols, byAddr: make(map[int]int)}
	for _, it := range items {
		f := it.f
		row, col := it.addr/cols, it.addr%cols
		b.SBA(row, col)
		switch {
		case f.PositionOnly:
			text, _ := encodeCells(cp, it.content, it.room)
			b.Data(text)

		case f.AttributeOnly:
			// No ending attribute here: the look deliberately carries on
			// until the next attribute byte, wherever that is, so it also
			// covers text that later PositionOnly items write.
			b.Attr(fieldAttribute(f.Color, f.Highlighting, false, false))
			text, _ := encodeCells(cp, it.content, it.room)
			b.Data(text)

		case f.Write || f.Bypass:
			ffw1, ffw2 := fieldFFW(f)
			attr := fieldAttribute(f.Color, f.Highlighting, f.Intense,
				f.Hidden)
			b.SF(ffw1, ffw2, ideographicFCW(f, cp), attr, it.length)
			var text []byte
			if f.Signed {
				text = signedContent(cp, it.content, it.length)
			} else {
				text, _ = encodeCells(cp, it.content, it.room)
			}
			b.Data(text)
			lay.byAddr[it.addr+1] = len(lay.inputs)
			lay.inputs = append(lay.inputs, inputField{
				name:       f.Name,
				addr:       it.addr + 1,
				length:     it.length,
				signed:     f.Signed,
				numeric:    f.Signed || f.NumericOnly,
				keepSpaces: f.KeepSpaces,
				bypass:     f.Bypass,
			})

		default:
			attr := fieldAttribute(f.Color, f.Highlighting, f.Intense,
				f.Hidden)
			b.Attr(attr)
			text, used := encodeCells(cp, it.content, it.room)
			b.Data(text)
			// An attribute governs every cell up to the next attribute,
			// so a coloured, underlined or reversed label would otherwise
			// carry its look over the blank cells after it, up to the next
			// field. End it with a normal attribute, if there is a free
			// cell before the next item.
			if end := it.addr + 1 + used; attr != 0x20 && end < it.next {
				b.Attr(0x20)
			}
		}
	}
	return lay
}

// buildScreen produces the complete record data and opcode for a
// ShowScreenOpts call.
//
// A full screen is one Put/Get record:
//
//	ESC 40 (or ESC 20 00 for 27x132)     clear unit
//	ESC 11 00 08                         WTD, CC1 none, CC2 unlock keyboard
//	01 07 00 00 00 <lastrow> 00 00 00    SOH: error line on the last row
//	fields...                            SBA + attribute / SF + data
//	13 <row> <col>                       IC: cursor position
//	ESC 52 00 08                         Read MDT Fields, unlock keyboard
//
// SOH resets every MDT, so it must come before the SF orders that set them.
//
// A NoClear update is a WTD with CC1 and CC2 both zero and only SBA,
// attribute and text orders, sent as Output Only, which changes nothing
// but the screen cells. If it defines input fields, CC2 unlocks the
// keyboard again after the SFs locked it; an output-only update leaves CC2
// alone, because an unlocking WTD sends the cursor home on some clients.
//
// MoveCursor turns that cursor jump into the point of the update:
//
//	ESC 11 20 08                         WTD, CC1 lock keyboard, CC2 unlock
//	fields...                            as above
//	13 <row> <col>                       IC: cursor goes here on unlock
//
// CC1 0x20 locks the keyboard without resetting MDTs or nulling fields, so
// the CC2 unlock takes effect even on a display that ignores an unlock
// while the keyboard is unlocked, and moves the cursor to the IC position.
// The pending read is not affected; see ScreenOpts.MoveCursor.
//
// Whenever a response is wanted a Read MDT Fields with CC2 unlock is added.
// Without a read the terminal doesn't send AID keys at all, and the unlock
// matters too: the previous AID locked the keyboard, and per the manual
// only an unlocking CC2 releases it, so a read without it would leave the
// operator unable to press anything. A new read replaces a pending one,
// which is harmless.
func buildScreen(screen Screen, values map[string]string,
	opts ScreenOpts, cp Codepage) ([]byte, byte, *layout, error) {

	rows, cols := screenDims(opts.AltScreen)
	items, err := placeFields(screen, values, rows, cols)
	if err == nil {
		err = checkDBCSTypes(items, cp)
	}
	if err != nil {
		return nil, 0, nil, err
	}

	var b Builder
	var lay *layout
	if !opts.NoClear {
		if rows == 24 && cols == 80 {
			b.ClearUnit()
		} else {
			b.ClearUnitAlternate()
		}
		mask, err := pfKeyMask(opts.NoDataKeys)
		if err != nil {
			return nil, 0, nil, err
		}
		b.WriteToDisplay(CC1None, CC2Unlock)
		b.SOH(rows-1, mask)
		lay = buildFields(&b, items, rows, cols, cp)
		b.IC(cursorPos(opts, rows, cols))
	} else {
		cc1, cc2 := CC1None, CC2None
		for _, it := range items {
			if it.isInput() {
				cc2 = CC2Unlock
				break
			}
		}
		if opts.MoveCursor {
			// Lock, then unlock after the orders: the unlock is what moves
			// the cursor to the IC below, and per GA21-9247 it only does
			// so when the keyboard was locked. CC1 0x20 resets no MDT.
			cc1, cc2 = CC1LockKeyboard, CC2Unlock
		}
		b.WriteToDisplay(cc1, cc2)
		lay = buildFields(&b, items, rows, cols, cp)
		if opts.MoveCursor {
			b.IC(cursorPos(opts, rows, cols))
		}
	}

	opcode := OpOutputOnly
	if !opts.NoResponse {
		b.ReadMDTFields(CC1None, CC2Unlock)
		opcode = OpPutGet
	}
	return b.Bytes(), opcode, lay, nil
}

// cursorPos returns the cursor position of opts, out of range values
// replaced by 0.
func cursorPos(opts ScreenOpts, rows, cols int) (int, int) {
	crow, ccol := opts.CursorRow, opts.CursorCol
	if crow < 0 || crow >= rows {
		crow = 0
	}
	if ccol < 0 || ccol >= cols {
		ccol = 0
	}
	return crow, ccol
}

// ShowScreenOpts sends a screen to the terminal and, unless
// opts.NoResponse is set, waits for the operator to press an AID key and
// returns the cursor position and the values of the Write fields.
//
// If a named field has an entry in values, that text is shown instead of
// the field's Content. values may be nil. Returned values have leading
// and trailing blanks trimmed unless the field has KeepSpaces.
//
// Fields outside the screen are silently skipped, like in go3270. Input
// field definitions the terminal would reject (overlapping fields, too
// short, too many, past the end of the screen) make ShowScreenOpts return
// an error without sending anything.
//
// One goroutine may wait in ShowScreenOpts while others send NoClear,
// NoResponse updates on the same connection; every record is written in
// one piece. Don't change the input fields from the other goroutine while
// a read is pending, or the response won't match the fields any more. A
// negative response provoked by such a background update is returned from
// the waiting call; see NegativeResponseError. To keep an update from
// overtaking a full screen built from older data, hold one lock while
// building and sending either, and pass it as ScreenOpts.SendLock to the
// call that waits: it is released as soon as that screen is sent.
//
// The library keeps a little state per connection. Unless the program uses
// RunTransactions, call Forget(conn) when the connection is finished.
func ShowScreenOpts(screen Screen, values map[string]string, conn net.Conn,
	opts ScreenOpts) (Response, error) {

	// SendLock must be released exactly once whichever way this returns.
	// The deferred call covers the early returns (and a panic); after the
	// explicit call that follows a successful send it does nothing.
	release := unlockOnce(opts.SendLock)
	defer release()

	cp := cpOrDefault(opts.Codepage)
	data, opcode, lay, err := buildScreen(screen, values, opts, cp)
	if err != nil {
		return Response{}, err
	}
	if err := sendRecord(conn, 0, opcode, data); err != nil {
		return Response{}, err
	}
	// A clearing screen cancels any earlier read; a read sent now is
	// outstanding until its answer arrives.
	if !opts.NoResponse {
		setReadPending(conn, true)
	} else if !opts.NoClear {
		setReadPending(conn, false)
	}
	// Only now, with the read state up to date: a goroutine waiting for
	// the lock may send a screen of its own, which updates it as well.
	release()

	if opts.PostSendCallback != nil {
		if err := opts.PostSendCallback(opts.CallbackData); err != nil {
			return Response{}, err
		}
	}
	if opts.NoResponse {
		return Response{}, nil
	}
	return readResponse(conn, lay, cp)
}

// unlockOnce returns a function that calls l.Unlock the first time it is
// called and does nothing after that, or nothing at all if l is nil. It is
// only meant for use by one goroutine.
func unlockOnce(l sync.Locker) func() {
	return func() {
		if l != nil {
			u := l
			l = nil
			u.Unlock()
		}
	}
}

// WaitResponse waits for the answer to a screen that was already sent,
// without sending anything. screen and opts (AltScreen, Codepage) must be
// the ones the screen was shown with, so the field data can be matched to
// the field names.
//
// It exists for read deadlines. Set one with conn.SetReadDeadline before
// ShowScreenOpts; if the deadline passes before the operator presses a key,
// ShowScreenOpts returns the timeout error (os.ErrDeadlineExceeded) while
// the terminal still has the screen and its pending read. Do whatever the
// timeout was for (a NoClear update, checking for shutdown), set a new
// deadline or clear it, and call WaitResponse to carry on waiting. Bytes
// that had already arrived when the deadline hit are kept, so nothing of
// the answer is lost.
func WaitResponse(conn net.Conn, screen Screen, opts ScreenOpts) (Response,
	error) {

	cp := cpOrDefault(opts.Codepage)
	lay, err := screenLayout(screen, opts, cp)
	if err != nil {
		return Response{}, err
	}
	return readResponse(conn, lay, cp)
}

// screenLayout works out the input field layout of a screen that has
// already been sent. Field lengths depend only on positions, so the values
// map doesn't matter.
func screenLayout(screen Screen, opts ScreenOpts, cp Codepage) (*layout,
	error) {

	rows, cols := screenDims(opts.AltScreen)
	items, err := placeFields(screen, nil, rows, cols)
	if err == nil {
		err = checkDBCSTypes(items, cp)
	}
	if err != nil {
		return nil, err
	}
	var scratch Builder
	return buildFields(&scratch, items, rows, cols, cp), nil
}

// Deprecated: use ShowScreenOpts with ScreenOpts{CursorRow: crow,
// CursorCol: ccol}. This always uses the global default code page.
func ShowScreen(screen Screen, values map[string]string, crow, ccol int,
	conn net.Conn) (Response, error) {

	return ShowScreenOpts(screen, values, conn,
		ScreenOpts{CursorRow: crow, CursorCol: ccol})
}

// Deprecated: use ShowScreenOpts with ScreenOpts.NoResponse set. This
// always uses the global default code page.
func ShowScreenNoResponse(screen Screen, values map[string]string,
	crow, ccol int, conn net.Conn) error {

	_, err := ShowScreenOpts(screen, values, conn,
		ScreenOpts{NoResponse: true, CursorRow: crow, CursorCol: ccol})
	return err
}

// pfKeyMask turns NoDataKeys into the 24 bit SOH mask Builder.SOH takes:
// bit n-1 stands for Fn. SOH sends it as three bytes, F24..F17, F16..F9
// and F8..F1, the highest key in the top bit of each byte.
func pfKeyMask(keys []AID) (uint32, error) {
	var mask uint32
	for _, k := range keys {
		n := functionKeyNumber(k)
		if n == 0 {
			return 0, fmt.Errorf("go5250: NoDataKeys: %s (%02X) is not a "+
				"function key F1-F24", AIDtoString(k), byte(k))
		}
		mask |= 1 << (n - 1)
	}
	return mask, nil
}

// functionKeyNumber returns n for AIDPFn, or 0 for other AIDs.
func functionKeyNumber(k AID) int {
	switch {
	case k >= AIDPF1 && k <= AIDPF12:
		return int(k-AIDPF1) + 1
	case k >= AIDPF13 && k <= AIDPF24:
		return int(k-AIDPF13) + 13
	}
	return 0
}

// signedContent lays out the initial value of a signed numeric field the
// way the terminal keeps it after Field Exit: the digits right-adjusted in
// the first length-1 cells and the sign in the last cell, '-' for a
// negative value and blank otherwise. That is also how the value comes
// back: "-42" sent as Content returns as "-42". The value is trimmed and a
// leading or trailing '-' marks it negative; if it is too long, its
// rightmost (least significant) characters are kept. Empty content leaves
// the field empty.
func signedContent(cp Codepage, content string, length int) []byte {
	v := strings.TrimSpace(content)
	if v == "" {
		return nil
	}
	neg := strings.HasPrefix(v, "-") || strings.HasSuffix(v, "-")
	v = strings.TrimSpace(strings.Trim(v, "-"))

	digits := length - 1
	enc, _ := encodeCells(cp, v, Cells(cp, v))
	if len(enc) > digits {
		enc = enc[len(enc)-digits:]
	}
	out := make([]byte, length)
	for i := range out {
		out[i] = 0x40 // EBCDIC blank
	}
	copy(out[digits-len(enc):digits], enc)
	if neg {
		if m, _ := encodeCells(cp, "-", 1); len(m) == 1 {
			out[digits] = m[0]
		}
	}
	return out
}

// trimValue applies the KeepSpaces rule to a returned value.
func trimValue(v string, keep bool) string {
	if keep {
		return v
	}
	return strings.TrimSpace(v)
}
