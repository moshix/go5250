// This file is part of https://github.com/moshix/go5250/

package go5250

// ESC introduces every 5250 command in a data stream.
const ESC byte = 0x04

// 5250 commands (the byte after ESC).
const (
	CmdClearUnit            byte = 0x40
	CmdClearUnitAlternate   byte = 0x20
	CmdClearFormatTable     byte = 0x50
	CmdWriteToDisplay       byte = 0x11
	CmdWriteErrorCode       byte = 0x21
	CmdWriteErrorCodeWindow byte = 0x22
	CmdRoll                 byte = 0x23
	CmdReadInputFields      byte = 0x42
	CmdReadMDTFields        byte = 0x52
	CmdReadMDTAlternate     byte = 0x82
	CmdReadScreen           byte = 0x62
	CmdReadImmediate        byte = 0x72
	CmdSaveScreen           byte = 0x02
	CmdRestoreScreen        byte = 0x12
	CmdWriteStructuredField byte = 0xf3
)

// Orders inside a Write To Display command.
const (
	OrderSOH  byte = 0x01 // start of header
	OrderRA   byte = 0x02 // repeat to address
	OrderEA   byte = 0x03 // erase to address
	OrderTD   byte = 0x10 // transparent data
	OrderSBA  byte = 0x11 // set buffer address
	OrderWEA  byte = 0x12 // write extended attribute
	OrderIC   byte = 0x13 // insert cursor
	OrderMC   byte = 0x14 // move cursor
	OrderWDSF byte = 0x15 // write to display structured field
	OrderSF   byte = 0x1d // start of field
)

// Control character 1 (first byte after WTD, Read Input, Read MDT). Every
// value except CC1None also locks the keyboard and resets a pending AID.
const (
	CC1None                  byte = 0x00
	CC1LockKeyboard          byte = 0x20
	CC1ResetMDTNonBypass     byte = 0x40
	CC1ResetMDTAll           byte = 0x60
	CC1NullMDTNonBypass      byte = 0x80
	CC1ResetMDTNullNonBypass byte = 0xa0
	CC1ResetMDTNullMDT       byte = 0xc0
	CC1ResetMDTAllNullAll    byte = 0xe0
)

// Control character 2 bits, applied after the rest of the command.
const (
	// CC2NoICOnUnlock unlocks without moving the cursor. GA21-9247 marks
	// this bit reserved; tn5250 defines it as TN5250_SESSION_CTL_IC_ULOCK.
	CC2NoICOnUnlock byte = 0x40
	CC2ResetBlink   byte = 0x20
	CC2SetBlink     byte = 0x10
	CC2Unlock       byte = 0x08 // unlock keyboard, reset pending AIDs
	CC2Alarm        byte = 0x04
	CC2MessageOff   byte = 0x02
	CC2MessageOn    byte = 0x01
)

// Field format word, first byte. FFW1Base is always set.
const (
	FFW1Base   byte = 0x40
	FFW1Bypass byte = 0x20
	FFW1Dup    byte = 0x10
	FFW1MDT    byte = 0x08

	// Shift/edit types in the low three bits.
	FFWAlphaShift    byte = 0x00
	FFWAlphaOnly     byte = 0x01
	FFWNumericShift  byte = 0x02
	FFWNumericOnly   byte = 0x03
	FFWKatakana      byte = 0x04
	FFWDigitsOnly    byte = 0x05
	FFWIO            byte = 0x06
	FFWSignedNumeric byte = 0x07
)

// Field format word, second byte.
const (
	FFW2AutoEnter      byte = 0x80
	FFW2FieldExit      byte = 0x40
	FFW2Monocase       byte = 0x20
	FFW2MandatoryEnter byte = 0x08

	// Adjust/fill in the low three bits.
	FFW2RightZeroFill  byte = 0x05
	FFW2RightBlankFill byte = 0x06
	FFW2MandatoryFill  byte = 0x07
)

// Builder assembles a 5250 data stream (the data part of one record) out of
// commands and orders. Addresses passed to its methods are 0-based like
// Field.Row and Field.Col; the builder converts them to the 1-based form
// used on the wire. The builder does not check addresses against a screen
// size or validate data bytes; that is up to the caller.
//
// Example, a hand-made screen with one input field:
//
//	var b Builder
//	b.ClearUnit().WriteToDisplay(CC1None, CC2Unlock).
//		SBA(0, 0).Attr(0x22).Data(cp.Encode("Name:")).
//		SBA(0, 6).SF(FFW1Base|FFW1MDT, 0, nil, 0x24, 10).
//		IC(0, 7).ReadMDTFields(CC1None, CC2None)
//	err := SendRecord(conn, OpPutGet, b.Bytes())
type Builder struct {
	buf []byte
}

// CC2None is a convenience zero value for control character 2.
const CC2None byte = 0x00

// Bytes returns the data stream built so far.
func (b *Builder) Bytes() []byte { return b.buf }

// Len returns the number of bytes built so far.
func (b *Builder) Len() int { return len(b.buf) }

// Reset empties the builder for reuse.
func (b *Builder) Reset() { b.buf = b.buf[:0] }

// Raw appends arbitrary bytes.
func (b *Builder) Raw(p ...byte) *Builder {
	b.buf = append(b.buf, p...)
	return b
}

// Data appends encoded text. It must not contain bytes 0x01-0x3F.
func (b *Builder) Data(p []byte) *Builder {
	b.buf = append(b.buf, p...)
	return b
}

// Attr appends a screen attribute byte (0x20-0x3F). It takes one cell.
func (b *Builder) Attr(a byte) *Builder {
	b.buf = append(b.buf, a)
	return b
}

// ClearUnit clears the screen to 24x80, the format table and any pending
// read, and locks the keyboard.
func (b *Builder) ClearUnit() *Builder { return b.Raw(ESC, CmdClearUnit) }

// ClearUnitAlternate is ClearUnit for the 27x132 screen.
func (b *Builder) ClearUnitAlternate() *Builder {
	return b.Raw(ESC, CmdClearUnitAlternate, 0x00)
}

// ClearFormatTable removes every input field definition but leaves the
// screen contents.
func (b *Builder) ClearFormatTable() *Builder {
	return b.Raw(ESC, CmdClearFormatTable)
}

// WriteToDisplay starts a WTD command. Orders and data follow.
func (b *Builder) WriteToDisplay(cc1, cc2 byte) *Builder {
	return b.Raw(ESC, CmdWriteToDisplay, cc1, cc2)
}

// SOH appends a Start of Header order with the error line on errorRow
// (0-based) and the given PF key data mask: bit n (0 = F1 ... 23 = F24)
// set means that key returns no field data. SOH resets MDTs and locks the
// keyboard, so it belongs before any SF in the same WTD.
func (b *Builder) SOH(errorRow int, pfMask uint32) *Builder {
	return b.Raw(OrderSOH, 7,
		0x00,             // reserved
		0x00,             // format ID
		0x00,             // no resequencing
		byte(errorRow+1), // error line, 1-based
		byte(pfMask>>16), // F24..F17
		byte(pfMask>>8),  // F16..F9
		byte(pfMask))     // F8..F1
}

// SBA sets the buffer address for the following orders and data.
func (b *Builder) SBA(row, col int) *Builder {
	return b.Raw(OrderSBA, byte(row+1), byte(col+1))
}

// IC sets the cursor (home) position, used when the keyboard is unlocked.
func (b *Builder) IC(row, col int) *Builder {
	return b.Raw(OrderIC, byte(row+1), byte(col+1))
}

// RA repeats ch from the current address up to and including row/col.
func (b *Builder) RA(row, col int, ch byte) *Builder {
	return b.Raw(OrderRA, byte(row+1), byte(col+1), ch)
}

// SF appends a Start of Field order for an input field at the current
// address: FFW, optional FCWs, the screen attribute and the field length.
// The attribute takes the current cell and the field data starts in the
// next one. The terminal writes a normal (0x20) attribute in the cell after
// the field's last data cell.
func (b *Builder) SF(ffw1, ffw2 byte, fcws []uint16, attr byte,
	length int) *Builder {

	b.buf = append(b.buf, OrderSF, ffw1, ffw2)
	for _, f := range fcws {
		b.buf = append(b.buf, byte(f>>8), byte(f))
	}
	return b.Raw(attr, byte(length>>8), byte(length))
}

// ReadInputFields queues a Read Input Fields command: the next AID key
// returns every input field.
func (b *Builder) ReadInputFields(cc1, cc2 byte) *Builder {
	return b.Raw(ESC, CmdReadInputFields, cc1, cc2)
}

// ReadMDTFields queues a Read MDT Fields command: the next AID key returns
// the fields whose modified data tag is on.
func (b *Builder) ReadMDTFields(cc1, cc2 byte) *Builder {
	return b.Raw(ESC, CmdReadMDTFields, cc1, cc2)
}

// ReadImmediate asks for the input fields right away (AID 0x00). It must be
// the last command in the record.
func (b *Builder) ReadImmediate() *Builder {
	return b.Raw(ESC, CmdReadImmediate)
}

// ReadScreen asks for the raw screen buffer. It must be the last command in
// the record.
func (b *Builder) ReadScreen() *Builder { return b.Raw(ESC, CmdReadScreen) }

// SaveScreen asks the terminal for an opaque copy of its state. It must be
// the last command in the record.
func (b *Builder) SaveScreen() *Builder { return b.Raw(ESC, CmdSaveScreen) }

// WriteErrorCode appends a Write Error Code command showing text (already
// encoded, attribute bytes included if wanted) on the error line. The
// keyboard stays locked until the operator presses Reset.
func (b *Builder) WriteErrorCode(text []byte) *Builder {
	b.Raw(ESC, CmdWriteErrorCode)
	return b.Data(text)
}

// Roll scrolls rows top..bottom (0-based, inclusive) by lines rows, down
// if down is true. lines must be 1..31.
func (b *Builder) Roll(down bool, lines, top, bottom int) *Builder {
	b1 := byte(lines & 0x1f)
	if down {
		b1 |= 0x80
	}
	return b.Raw(ESC, CmdRoll, b1, byte(top+1), byte(bottom+1))
}
