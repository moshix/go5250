// This file is part of https://github.com/moshix/go5250/

// Package fake5250 is a small in-process 5250 display station for tests.
// It speaks the client side of TN5250 over any net.Conn (normally one end
// of net.Pipe), keeps a screen buffer, a format table with MDT flags, the
// keyboard state, the cursor and the pending read the way the 5250
// Functions Reference describes them, and lets a test type into fields and
// press keys.
//
// It deliberately checks the host's data stream strictly: anything the
// manual says a display rejects produces a negative response, which the
// test can inspect with Negatives.
package fake5250

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// Codec converts text; go5250 code pages satisfy it.
type Codec interface {
	Encode(s string) []byte
	Decode(b []byte) string
}

// EnvVar is a NEW-ENVIRON variable the terminal reports.
type EnvVar struct {
	Name, Value string
	UserVar     bool // send with the USERVAR tag instead of VAR
}

// Options configure a Terminal.
type Options struct {
	TermType         string // default "IBM-3179-2"
	Env              []EnvVar
	RefuseNewEnviron bool // answer DO NEW-ENVIRON with WONT
	// LockOnReadImmediate locks the keyboard after answering Read
	// Immediate, as tn5250-based clients do. The manual leaves the
	// keyboard alone, which is the default.
	LockOnReadImmediate bool
	// CheckFields turns on the mandatory enter (0007) and mandatory fill
	// (0014) checks the manual describes for aid-generating keys. It is
	// off by default because tn5250 and the emulators derived from it
	// don't perform them, and because it is not known whether a display
	// counts a field whose MDT the host preset as entered; with the check
	// on, the fake only counts fields the operator keyed into.
	CheckFields bool
	Codec       Codec // required
}

// Errors from the keyboard functions.
var (
	ErrLocked     = errors.New("fake5250: keyboard locked")
	ErrNoRead     = errors.New("fake5250: no read pending, key dropped")
	ErrNotInField = errors.New("fake5250: cursor not in an input field")
	ErrFieldFull  = errors.New("fake5250: text does not fit in the field")
	// ErrOperator means the key was refused with an operator error
	// (0005 protected field, 0007 mandatory enter, 0014 mandatory fill);
	// see ErrorCode.
	ErrOperator = errors.New("fake5250: operator error")
	// ErrProtected is returned for keying into a bypass field: the
	// terminal is then in operator error 0005 (GA21-9247, "cursor in a
	// protected field"), as tn5250 does. It wraps ErrOperator.
	ErrProtected = fmt.Errorf("%w 0005: cursor in a bypass field",
		ErrOperator)
)

const (
	esc = 0x04

	cmdClearUnit    = 0x40
	cmdClearUnitAlt = 0x20
	cmdClearFmt     = 0x50
	cmdWTD          = 0x11
	cmdWEC          = 0x21
	cmdRoll         = 0x23
	cmdReadInput    = 0x42
	cmdReadMDT      = 0x52
	cmdReadScreen   = 0x62
	cmdReadImmed    = 0x72
	cmdSave         = 0x02
	cmdRestore      = 0x12

	ordSOH = 0x01
	ordRA  = 0x02
	ordSBA = 0x11
	ordIC  = 0x13
	ordSF  = 0x1d

	// Sense codes for negative responses.
	nrInvalidCommand = 0x10030101
	nrInvalidCUA     = 0x10030105
	nrShortStream    = 0x10050121
	nrBadAddress     = 0x10050122
	nrRABackwards    = 0x10050123
	nrBadSFLength    = 0x10050125
	nrNotAscending   = 0x10050126
	nrBadRestore     = 0x10050127
	nrFieldPastEnd   = 0x10050128
	nrFormatOverflow = 0x10050129
	nrDataPastEnd    = 0x1005012a
	nrBadSOHLength   = 0x1005012b
	nrBadRoll        = 0x1005012c
	nrBadAttribute   = 0x10050130
)

// field is one format table entry.
type field struct {
	start  int // address of the first data cell
	length int
	ffw1   byte
	ffw2   byte
	attr   byte
	mdt    bool
	fcws   []uint16
	// entered is set once the operator keys into the field; the
	// mandatory enter and mandatory fill checks look at it, not at the
	// MDT bit, which the host may have preset.
	entered bool
}

func (f *field) bypass() bool { return f.ffw1&0x20 != 0 }
func (f *field) signed() bool { return f.ffw1&0x07 == 0x07 }
func (f *field) end() int     { return f.start + f.length - 1 }

// FieldInfo describes a format table entry for tests.
type FieldInfo struct {
	Row, Col   int // first data cell, 0-based
	Length     int
	FFW1, FFW2 byte
	Attr       byte
	MDT        bool
	FCWs       []uint16 // field control words from the SF order
}

// snapshot is a saved terminal state (Save Screen).
type snapshot struct {
	rows, cols int
	buf        []byte
	fields     []field
	header     []byte
	masterMDT  bool
	readCmd    byte
	cursor     int
}

// Terminal is a fake 5250 display.
type Terminal struct {
	conn net.Conn
	opt  Options
	out  chan []byte
	done chan struct{} // closed when the reader stops

	mu      sync.Mutex
	changed chan struct{} // closed and replaced on every state change

	rows, cols int
	buf        []byte
	fields     []*field // ascending by start
	header     []byte
	masterMDT  bool
	kbLocked   bool
	errState   bool // pre-help error state
	errorCode  int
	errorLine  []byte
	readCmd    byte // pending Read Input/MDT command, 0 if none
	cursor     int
	icSet      bool
	icAddr     int
	alarms     int
	msgLight   bool
	records    int
	negatives  []uint32
	telnetIn   int // IAC verbs received
	termSent   bool
	saves      map[uint32]snapshot
	nextSave   uint32
	loopErr    error
}

// New attaches a terminal to conn and starts its reader and writer. The
// terminal answers telnet negotiation on its own.
func New(conn net.Conn, opt Options) *Terminal {
	if opt.TermType == "" {
		opt.TermType = "IBM-3179-2"
	}
	t := &Terminal{
		conn:    conn,
		opt:     opt,
		out:     make(chan []byte, 1024),
		done:    make(chan struct{}),
		changed: make(chan struct{}),
		saves:   make(map[uint32]snapshot),
	}
	t.clearUnit(24, 80)
	t.kbLocked = true
	go t.writer()
	go t.reader()
	return t
}

// Close closes the connection.
func (t *Terminal) Close() error { return t.conn.Close() }

func (t *Terminal) writer() {
	for {
		select {
		case b := <-t.out:
			if _, err := t.conn.Write(b); err != nil {
				return
			}
		case <-t.done:
			return
		}
	}
}

// notify wakes up Wait callers. Must be called with mu held.
func (t *Terminal) notify() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// Wait blocks until cond returns true or the timeout passes and reports
// whether cond became true. cond may call the Terminal's getters.
func (t *Terminal) Wait(timeout time.Duration, cond func() bool) bool {
	deadline := time.After(timeout)
	for {
		t.mu.Lock()
		ch := t.changed
		t.mu.Unlock()
		if cond() {
			return true
		}
		select {
		case <-ch:
		case <-deadline:
			return cond()
		}
	}
}

// --- telnet ---------------------------------------------------------------

// queue hands bytes to the writer; dropped once the connection is gone.
func (t *Terminal) queue(b []byte) {
	select {
	case t.out <- b:
	case <-t.done:
	}
}

func (t *Terminal) sendRaw(b ...byte) { t.queue(b) }

func (t *Terminal) reader() {
	r := bufio.NewReader(t.conn)
	var rec, sb []byte
	const (
		sData = iota
		sIAC
		sVerb
		sSB
		sSBIAC
	)
	state := sData
	var verb byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			t.mu.Lock()
			t.loopErr = err
			t.notify()
			t.mu.Unlock()
			close(t.done)
			return
		}
		switch state {
		case sData:
			if c == 0xff {
				state = sIAC
			} else {
				rec = append(rec, c)
			}
		case sIAC:
			switch c {
			case 0xff:
				rec = append(rec, 0xff)
				state = sData
			case 0xef: // EOR
				if len(rec) > 0 {
					t.processRecord(rec)
				}
				rec = nil
				state = sData
			case 0xfb, 0xfc, 0xfd, 0xfe:
				verb = c
				state = sVerb
			case 0xfa:
				sb = sb[:0]
				state = sSB
			default:
				state = sData
			}
		case sVerb:
			t.doVerb(verb, c)
			state = sData
		case sSB:
			if c == 0xff {
				state = sSBIAC
			} else {
				sb = append(sb, c)
			}
		case sSBIAC:
			if c == 0xf0 {
				t.doSB(sb)
				state = sData
			} else {
				sb = append(sb, c)
				state = sSB
			}
		}
	}
}

// doVerb answers every DO and WILL, like several real clients do, even
// when it is the host's acknowledgement of our own answer. A host that
// acknowledges acknowledgements would loop forever with this client.
func (t *Terminal) doVerb(verb, opt byte) {
	t.mu.Lock()
	t.telnetIn++
	t.notify()
	t.mu.Unlock()
	ok := opt == 0x00 || opt == 0x18 || opt == 0x19 || opt == 0x27
	if opt == 0x27 && t.opt.RefuseNewEnviron {
		ok = false
	}
	switch verb {
	case 0xfd: // DO
		if ok {
			t.sendRaw(0xff, 0xfb, opt)
		} else {
			t.sendRaw(0xff, 0xfc, opt)
		}
	case 0xfb: // WILL
		if ok {
			t.sendRaw(0xff, 0xfd, opt)
		} else {
			t.sendRaw(0xff, 0xfe, opt)
		}
	}
}

func (t *Terminal) doSB(sb []byte) {
	if len(sb) < 2 || sb[1] != 0x01 { // SEND
		return
	}
	switch sb[0] {
	case 0x18:
		out := []byte{0xff, 0xfa, 0x18, 0x00}
		out = append(out, t.opt.TermType...)
		t.sendRaw(append(out, 0xff, 0xf0)...)
		t.mu.Lock()
		t.termSent = true
		t.mu.Unlock()
	case 0x27:
		out := []byte{0xff, 0xfa, 0x27, 0x00}
		for _, v := range t.opt.Env {
			if v.UserVar {
				out = append(out, 0x03)
			} else {
				out = append(out, 0x00)
			}
			out = append(out, v.Name...)
			out = append(out, 0x01)
			out = append(out, v.Value...)
		}
		t.sendRaw(append(out, 0xff, 0xf0)...)
	}
}

// send frames a GDS record and queues it.
func (t *Terminal) send(flags, opcode byte, data []byte) {
	n := 10 + len(data)
	rec := []byte{byte(n >> 8), byte(n), 0x12, 0xa0, 0, 0, 4, flags, 0,
		opcode}
	rec = append(rec, data...)
	out := make([]byte, 0, len(rec)+4)
	for _, c := range rec {
		out = append(out, c)
		if c == 0xff {
			out = append(out, 0xff)
		}
	}
	t.queue(append(out, 0xff, 0xef))
}

// --- record processing ------------------------------------------------------

func (t *Terminal) processRecord(rec []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.notify()
	t.records++
	if len(rec) < 10 || rec[2] != 0x12 || rec[3] != 0xa0 {
		t.negative(nrInvalidCommand)
		return
	}
	data := rec[6+int(rec[6]):]
	switch rec[9] {
	case 0x0b:
		t.msgLight = true
	case 0x0c:
		t.msgLight = false
	case 0x0a:
		t.send(0, 0x0a, nil)
		return
	}
	if sense := t.processStream(data); sense != 0 {
		t.negative(sense)
	}
}

func (t *Terminal) negative(sense uint32) {
	t.negatives = append(t.negatives, sense)
	t.send(0x80, 0x00, []byte{byte(sense >> 24), byte(sense >> 16),
		byte(sense >> 8), byte(sense)})
}

func (t *Terminal) cells() int { return t.rows * t.cols }

func (t *Terminal) clearUnit(rows, cols int) {
	t.rows, t.cols = rows, cols
	t.buf = make([]byte, rows*cols)
	t.fields = nil
	t.header = nil
	t.masterMDT = false
	t.kbLocked = true
	t.errState = false
	t.errorLine = nil
	t.readCmd = 0
	t.cursor = 0
	t.icSet = false
}

// processStream runs the commands of one record and returns a sense code
// if the terminal would reject it (0 if all is well).
func (t *Terminal) processStream(d []byte) uint32 {
	p := 0
	for p < len(d) {
		if d[p] != esc || p+1 >= len(d) {
			return nrInvalidCommand
		}
		cmd := d[p+1]
		p += 2
		var sense uint32
		switch cmd {
		case cmdClearUnit:
			t.clearUnit(24, 80)
		case cmdClearUnitAlt:
			if p >= len(d) || (d[p] != 0x00 && d[p] != 0x80) {
				return nrInvalidCUA
			}
			p++
			t.clearUnit(27, 132)
		case cmdClearFmt:
			t.fields = nil
			t.masterMDT = false
			t.kbLocked = true
		case cmdWTD:
			p, sense = t.wtd(d, p)
		case cmdWEC:
			p, sense = t.wec(d, p)
		case cmdReadInput, cmdReadMDT:
			if p+2 > len(d) {
				return nrShortStream
			}
			// The read is queued; the keyboard state only changes through
			// the control characters, so a read without CC2 unlock after
			// an AID leaves the keyboard locked.
			t.applyCC1(d[p])
			t.applyCC2(d[p+1])
			p += 2
			t.readCmd = cmd
		case cmdReadScreen:
			t.send(0, 0x00, append([]byte(nil), t.buf...))
			return 0
		case cmdReadImmed:
			reply := []byte{byte(t.cursor/t.cols + 1),
				byte(t.cursor%t.cols + 1), 0x00}
			if t.masterMDT {
				reply = t.appendInputFields(reply)
			}
			t.send(0, 0x03, reply)
			if t.opt.LockOnReadImmediate {
				t.kbLocked = true
			}
			return 0
		case cmdSave:
			t.nextSave++
			id := t.nextSave
			t.saves[id] = t.snapshot()
			t.send(0, 0x04, []byte{esc, cmdRestore, byte(id >> 24),
				byte(id >> 16), byte(id >> 8), byte(id)})
			return 0
		case cmdRestore:
			if p+4 > len(d) {
				return nrBadRestore
			}
			id := uint32(d[p])<<24 | uint32(d[p+1])<<16 |
				uint32(d[p+2])<<8 | uint32(d[p+3])
			s, ok := t.saves[id]
			if !ok {
				return nrBadRestore
			}
			t.restore(s)
			p += 4
		case cmdRoll:
			p, sense = t.roll(d, p)
		default:
			return nrInvalidCommand
		}
		if sense != 0 {
			return sense
		}
	}
	return 0
}

// applyCC1 performs the control character 1 actions. Every value but 0
// locks the keyboard.
func (t *Terminal) applyCC1(cc1 byte) bool {
	cc1 &= 0xe0
	if cc1 == 0 {
		return false
	}
	t.kbLocked = true
	resetNonBypass := cc1 == 0x40 || cc1 == 0xa0 || cc1 == 0xc0
	resetAll := cc1 == 0x60 || cc1 == 0xe0
	nullMDT := cc1 == 0x80 || cc1 == 0xc0
	nullAll := cc1 == 0xa0 || cc1 == 0xe0
	for _, f := range t.fields {
		if !f.bypass() && (nullAll || (nullMDT && f.mdt)) {
			for i := f.start; i <= f.end(); i++ {
				t.buf[i] = 0
			}
		}
		if resetAll || (resetNonBypass && !f.bypass()) {
			f.mdt = false
		}
	}
	if resetAll || resetNonBypass {
		t.masterMDT = false
		for _, f := range t.fields {
			if f.mdt {
				t.masterMDT = true
			}
		}
	}
	return true
}

func (t *Terminal) applyCC2(cc2 byte) {
	if cc2&0x04 != 0 {
		t.alarms++
	}
	if cc2&0x01 != 0 {
		t.msgLight = true
	} else if cc2&0x02 != 0 {
		t.msgLight = false
	}
	if cc2&0x08 != 0 && !t.errState {
		t.kbLocked = false
	}
}

// addr checks a 1-based row/col pair and converts it to an address.
func (t *Terminal) addr(r, c byte) (int, bool) {
	if r == 0 || int(r) > t.rows || c == 0 || int(c) > t.cols {
		return 0, false
	}
	return (int(r)-1)*t.cols + int(c) - 1, true
}

// wtd processes a Write To Display command starting at its CC1.
func (t *Terminal) wtd(d []byte, p int) (int, uint32) {
	if p+2 > len(d) {
		return p, nrShortStream
	}
	cc1, cc2 := d[p], d[p+1]
	p += 2
	wasUnlocked := !t.kbLocked
	locked := t.applyCC1(cc1)
	a := 0 // without SBA, data starts at row 1 col 1
	for p < len(d) && d[p] != esc {
		c := d[p]
		p++
		switch c {
		case ordSOH:
			if p >= len(d) {
				return p, nrShortStream
			}
			n := int(d[p])
			if n < 1 || n > 7 || p+1+n > len(d) {
				return p, nrBadSOHLength
			}
			t.header = append([]byte(nil), d[p+1:p+1+n]...)
			p += 1 + n
			// SOH starts a new format: it resets the MDTs and, like
			// common clients, clears the format table.
			t.fields = nil
			t.masterMDT = false
			t.kbLocked = true
			locked = true
		case ordSBA, ordIC:
			if p+2 > len(d) {
				return p, nrShortStream
			}
			na, ok := t.addr(d[p], d[p+1])
			if !ok {
				return p, nrBadAddress
			}
			p += 2
			if c == ordSBA {
				a = na
			} else {
				t.icSet, t.icAddr = true, na
			}
		case ordRA:
			if p+3 > len(d) {
				return p, nrShortStream
			}
			end, ok := t.addr(d[p], d[p+1])
			if !ok {
				return p, nrBadAddress
			}
			if end < a {
				return p, nrRABackwards
			}
			for i := a; i <= end; i++ {
				t.buf[i] = d[p+2]
			}
			a = end + 1
			p += 3
		case ordSF:
			var sense uint32
			var input bool
			p, a, input, sense = t.sf(d, p, a)
			if sense != 0 {
				return p, sense
			}
			if input {
				locked = true
			}
		case 0x03, 0x10, 0x12, 0x14, 0x15:
			// EA, TD, WEA, MC, WDSF: not implemented by this display.
			return p, nrInvalidCommand
		default:
			if a >= t.cells() {
				return p, nrDataPastEnd
			}
			t.buf[a] = c
			a++
		}
	}

	// Cursor: left alone if the keyboard was unlocked before and nothing in
	// this WTD locked it. Otherwise it goes to the IC position, else the
	// first non-bypass field, else row 1 col 1, unless CC2 0x40 (tn5250)
	// asks for the unlock not to move it.
	if !(wasUnlocked && !locked) && cc2&0x40 == 0 {
		t.cursor = t.home()
	}
	t.applyCC2(cc2)
	return p, 0
}

func (t *Terminal) home() int {
	if t.icSet {
		return t.icAddr
	}
	for _, f := range t.fields {
		if !f.bypass() {
			return f.start
		}
	}
	return 0
}

// sf processes a Start of Field order; p points after the 0x1D.
func (t *Terminal) sf(d []byte, p, a int) (int, int, bool, uint32) {
	if p >= len(d) {
		return p, a, false, nrShortStream
	}
	input := d[p]&0xe0 != 0x20
	var ffw1, ffw2 byte
	var fcws []uint16
	if input {
		if p+2 > len(d) {
			return p, a, false, nrShortStream
		}
		ffw1, ffw2 = d[p], d[p+1]
		p += 2
		// FCWs until the attribute byte.
		for p+1 < len(d) && d[p]&0xe0 != 0x20 {
			fcws = append(fcws, uint16(d[p])<<8|uint16(d[p+1]))
			p += 2
		}
	}
	if p+3 > len(d) {
		return p, a, input, nrShortStream
	}
	attr := d[p]
	length := int(d[p+1])<<8 | int(d[p+2])
	p += 3
	if attr < 0x20 || attr > 0x3f {
		return p, a, input, nrBadAttribute
	}
	if a >= t.cells() {
		return p, a, input, nrBadAddress
	}
	t.buf[a] = attr
	start := a + 1
	if !input {
		return p, start, false, 0
	}

	f := &field{start: start, length: length, ffw1: ffw1, ffw2: ffw2,
		attr: attr, mdt: ffw1&0x08 != 0, fcws: fcws}
	if length < 1 || (f.signed() && length < 2) {
		return p, a, input, nrBadSFLength
	}
	if start+length > t.cells() {
		return p, a, input, nrFieldPastEnd
	}
	t.kbLocked = true

	// Redefining an existing field: new FFW and attribute, the rest stays
	// and no ending attribute is written.
	for _, old := range t.fields {
		if old.start == start {
			old.ffw1, old.ffw2, old.attr = ffw1, ffw2, attr
			old.mdt = f.mdt
			if f.mdt {
				t.masterMDT = true
			}
			return p, start, true, 0
		}
	}
	if n := len(t.fields); n > 0 && a <= t.fields[n-1].end() {
		return p, a, input, nrNotAscending
	}
	if len(t.fields) >= 127 {
		return p, a, input, nrFormatOverflow
	}
	t.fields = append(t.fields, f)
	if f.mdt {
		t.masterMDT = true
	}
	// The controller writes a normal attribute after the field.
	endAttr := f.end() + 1
	if endAttr >= t.cells() {
		endAttr = 0
	}
	t.buf[endAttr] = 0x20
	return p, start, true, 0
}

// wec processes Write Error Code: optional IC, then text up to the next
// command. The text goes to the error line and the keyboard locks in the
// pre-help error state.
func (t *Terminal) wec(d []byte, p int) (int, uint32) {
	if p+3 <= len(d) && d[p] == ordIC {
		na, ok := t.addr(d[p+1], d[p+2])
		if !ok {
			return p, nrBadAddress
		}
		t.cursor = na
		p += 3
	}
	start := p
	for p < len(d) && d[p] != esc {
		p++
	}
	t.errorLine = append([]byte(nil), d[start:p]...)
	t.errState = true
	t.errorCode = 0
	t.kbLocked = true
	return p, 0
}

func (t *Terminal) roll(d []byte, p int) (int, uint32) {
	if p+3 > len(d) {
		return p, nrShortStream
	}
	b1, top, bot := d[p], int(d[p+1]), int(d[p+2])
	p += 3
	n := int(b1 & 0x1f)
	if top < 1 || bot > t.rows || top > bot || n == 0 {
		return p, nrBadRoll
	}
	top--
	bot--
	rowsN := bot - top + 1
	old := append([]byte(nil), t.buf[top*t.cols:(bot+1)*t.cols]...)
	for r := 0; r < rowsN; r++ {
		src := r + n // roll up: row r shows old row r+n
		if b1&0x80 != 0 {
			src = r - n
		}
		dst := t.buf[(top+r)*t.cols : (top+r+1)*t.cols]
		if src < 0 || src >= rowsN {
			clear(dst)
		} else {
			copy(dst, old[src*t.cols:(src+1)*t.cols])
		}
	}
	return p, 0
}

func (t *Terminal) snapshot() snapshot {
	s := snapshot{rows: t.rows, cols: t.cols,
		buf:       append([]byte(nil), t.buf...),
		header:    append([]byte(nil), t.header...),
		masterMDT: t.masterMDT, readCmd: t.readCmd, cursor: t.cursor}
	for _, f := range t.fields {
		s.fields = append(s.fields, *f)
	}
	return s
}

func (t *Terminal) restore(s snapshot) {
	t.rows, t.cols = s.rows, s.cols
	t.buf = append([]byte(nil), s.buf...)
	t.header = append([]byte(nil), s.header...)
	t.fields = nil
	for _, f := range s.fields {
		f := f
		t.fields = append(t.fields, &f)
	}
	t.masterMDT, t.readCmd, t.cursor = s.masterMDT, s.readCmd, s.cursor
	t.kbLocked = false
	t.errState = false
	t.errorLine = nil
}

// --- inbound data -----------------------------------------------------------

// minus is the EBCDIC '-' of the terminal's code page.
func (t *Terminal) minus() byte {
	b := t.opt.Codec.Encode("-")
	if len(b) == 1 {
		return b[0]
	}
	return 0x60
}

// fieldData returns a field's value the way Read MDT Fields sends it:
// trailing nulls removed, other nulls as blanks. A signed numeric field
// loses its sign cell, and a '-' there turns the zone of the last digit
// into 0xD.
func (t *Terminal) fieldData(f *field, full bool) []byte {
	data := append([]byte(nil), t.buf[f.start:f.start+f.length]...)
	neg := false
	if f.signed() {
		neg = data[len(data)-1] == t.minus()
		data = data[:len(data)-1]
	}
	if !full {
		for len(data) > 0 && data[len(data)-1] == 0 {
			data = data[:len(data)-1]
		}
	}
	for i, c := range data {
		if c == 0 {
			data[i] = 0x40
		}
	}
	if neg && len(data) > 0 {
		last := data[len(data)-1]
		data[len(data)-1] = 0xd0 | last&0x0f
	}
	return data
}

// appendInputFields appends every input field in Read Input format.
func (t *Terminal) appendInputFields(b []byte) []byte {
	for _, f := range t.fields {
		b = append(b, t.fieldData(f, true)...)
	}
	return b
}

// keyMasked reports whether SOH masks field data for a function key.
func (t *Terminal) keyMasked(aid byte) bool {
	if len(t.header) < 7 {
		return false
	}
	n := 0
	switch {
	case aid >= 0x31 && aid <= 0x3c:
		n = int(aid-0x31) + 1
	case aid >= 0xb1 && aid <= 0xbc:
		n = int(aid-0xb1) + 13
	default:
		return false
	}
	// header[4..6]: F24..F17, F16..F9, F8..F1, lowest bit = lowest key.
	byteIdx := 6 - (n-1)/8
	return t.header[byteIdx]&(1<<((n-1)%8)) != 0
}

// PressAID presses an AID key. It only works while the keyboard is
// unlocked and a read is pending; otherwise the key is dropped and an
// error returned.
func (t *Terminal) PressAID(aid byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.notify()
	if t.kbLocked || t.errState {
		return ErrLocked
	}
	if t.readCmd == 0 {
		return ErrNoRead
	}
	reply := []byte{byte(t.cursor/t.cols + 1), byte(t.cursor%t.cols + 1),
		aid}
	noData := aid == 0xbd || aid == 0xf3 || aid == 0xf6 || aid == 0xf8 ||
		t.keyMasked(aid)
	if code, f := t.fieldCheck(aid); t.opt.CheckFields && code != 0 {
		t.errState = true
		t.errorCode = code
		t.cursor = f.start
		return ErrOperator
	}
	if !noData {
		switch t.readCmd {
		case cmdReadMDT:
			for _, f := range t.fields {
				if !f.mdt {
					continue
				}
				reply = append(reply, ordSBA, byte(f.start/t.cols+1),
					byte(f.start%t.cols+1))
				reply = append(reply, t.fieldData(f, false)...)
			}
		case cmdReadInput:
			if t.masterMDT {
				reply = t.appendInputFields(reply)
			}
		}
	}
	opcode := byte(0x03)
	if aid == 0xf6 || aid == 0xf8 {
		opcode = 0x00 // as some clients do for Print/Record Backspace
	}
	t.readCmd = 0
	t.kbLocked = true
	t.send(0, opcode, reply)
	return nil
}

// fieldCheck performs the checks the manual (GA21-9247, aid-generating
// keys) describes before an AID is sent:
//
//   - leaving an active mandatory fill field (the cursor is in it, the
//     operator has keyed into it, and it still contains a null) is error
//     0014, for Enter, Roll and every function key;
//   - for Enter, Roll and every function key, with the master MDT on, a
//     mandatory enter field the operator hasn't keyed into is error 0007.
//     The SOH PF key mask doesn't change that (GA21-9247 pp.125-126): it
//     only keeps the data from being sent.
//
// Clear, Help, Print and Record Backspace are never checked. It returns 0
// when the key may go ahead.
func (t *Terminal) fieldCheck(aid byte) (int, *field) {
	switch aid {
	case 0xbd, 0xf3, 0xf6, 0xf8:
		return 0, nil
	}
	if f := t.fieldAt(t.cursor); f != nil && f.ffw2&0x07 == 0x07 &&
		f.entered {
		for _, c := range t.buf[f.start : f.end()+1] {
			if c == 0 {
				return 14, f
			}
		}
	}
	if !t.masterMDT {
		return 0, nil
	}
	for _, f := range t.fields {
		if f.ffw2&0x08 != 0 && !f.entered {
			return 7, f
		}
	}
	return 0, nil
}

// fieldAt returns the input field containing address a.
func (t *Terminal) fieldAt(a int) *field {
	for _, f := range t.fields {
		if a >= f.start && a <= f.end() {
			return f
		}
	}
	return nil
}

// SetCursor moves the cursor (0-based).
func (t *Terminal) SetCursor(row, col int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cursor = row*t.cols + col
	t.notify()
}

// Type types text at the cursor, which must be in an input field that is
// not a bypass field (that is operator error 0005, ErrProtected). The
// text must fit before the end of the field. In a signed numeric field
// the digits are right adjusted and a leading '-' goes into the sign
// cell. The field's MDT is set.
func (t *Terminal) Type(text string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.notify()
	if t.kbLocked || t.errState {
		return ErrLocked
	}
	f := t.fieldAt(t.cursor)
	if f == nil {
		return ErrNotInField
	}
	if f.bypass() {
		return t.protected()
	}
	if f.ffw2&0x20 != 0 {
		text = strings.ToUpper(text)
	}
	if f.signed() {
		neg := strings.HasPrefix(text, "-")
		digits := t.opt.Codec.Encode(strings.TrimPrefix(text, "-"))
		if len(digits) > f.length-1 {
			return ErrFieldFull
		}
		cells := t.buf[f.start : f.start+f.length]
		clear(cells)
		copy(cells[f.length-1-len(digits):], digits)
		if neg {
			cells[f.length-1] = t.minus()
		}
	} else {
		b := t.opt.Codec.Encode(text)
		if t.cursor+len(b)-1 > f.end() {
			return ErrFieldFull
		}
		copy(t.buf[t.cursor:], b)
		t.cursor += len(b)
		if t.cursor > f.end() {
			t.cursor = f.end()
		}
	}
	f.mdt = true
	f.entered = true
	t.masterMDT = true
	return nil
}

// protected refuses a data key in a bypass field: the manual makes that
// operator error 0005 and leaves the field unchanged. Must be called with
// mu held.
func (t *Terminal) protected() error {
	t.errState = true
	t.errorCode = 5
	return ErrProtected
}

// TypeAt moves the cursor and types.
func (t *Terminal) TypeAt(row, col int, text string) error {
	t.SetCursor(row, col)
	return t.Type(text)
}

// EraseEOF nulls the input field from the cursor to its end (Erase EOF
// key) and sets its MDT. In a bypass field it is operator error 0005.
func (t *Terminal) EraseEOF() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.notify()
	if t.kbLocked || t.errState {
		return ErrLocked
	}
	f := t.fieldAt(t.cursor)
	if f == nil {
		return ErrNotInField
	}
	if f.bypass() {
		return t.protected()
	}
	clear(t.buf[t.cursor : f.end()+1])
	f.mdt = true
	f.entered = true
	t.masterMDT = true
	return nil
}

// FieldAdvance presses Field Advance (Tab): the cursor goes to the first
// position of the next field that is not a bypass field, wrapping around
// to the first one. Without such fields it goes to the IC address, or row
// 1 column 1 (GA21-9247, Field Advance key).
func (t *Terminal) FieldAdvance() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	defer t.notify()
	if t.kbLocked || t.errState {
		return ErrLocked
	}
	var first *field
	for _, f := range t.fields {
		if f.bypass() {
			continue
		}
		if first == nil {
			first = f
		}
		if f.start > t.cursor {
			t.cursor = f.start
			return nil
		}
	}
	switch {
	case first != nil:
		t.cursor = first.start
	case t.icSet:
		t.cursor = t.icAddr
	default:
		t.cursor = 0
	}
	return nil
}

// SysReq presses System Request.
func (t *Terminal) SysReq() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.send(0x04, 0x00, nil)
}

// Attn presses Attention.
func (t *Terminal) Attn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.send(0x40, 0x00, nil)
}

// OperatorError puts the terminal into an operator error state with the
// given code, as if the operator had made a mistake.
func (t *Terminal) OperatorError(code int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.errState = true
	t.errorCode = code
	t.notify()
}

// Help presses Help. In an error state it sends the error code with the
// HLP flag; otherwise it is an ordinary AID key.
func (t *Terminal) Help() error {
	t.mu.Lock()
	if t.errState {
		c := t.errorCode
		// Error codes travel as packed decimal: 0005 -> 00 05.
		bcd := []byte{byte((c/1000%10)<<4 | c/100%10),
			byte((c/10%10)<<4 | c%10)}
		t.send(0x01, 0x00, bcd)
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()
	return t.PressAID(0xf3)
}

// Reset presses the Reset key: leaves an error state and restores the
// error line.
func (t *Terminal) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.errState {
		t.errState = false
		t.errorLine = nil
		t.kbLocked = false
	}
	t.notify()
}

// --- inspection -------------------------------------------------------------

// Row returns the text of screen row r (0-based); attributes and nulls
// show as blanks.
func (t *Terminal) Row(r int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rowText(r)
}

func (t *Terminal) rowText(r int) string {
	if r < 0 || r >= t.rows {
		return ""
	}
	b := append([]byte(nil), t.buf[r*t.cols:(r+1)*t.cols]...)
	for i, c := range b {
		if c < 0x40 && c != 0x0e && c != 0x0f {
			b[i] = 0x40
		}
	}
	return t.opt.Codec.Decode(b)
}

// Screen returns all rows.
func (t *Terminal) Screen() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, t.rows)
	for r := range out {
		out[r] = t.rowText(r)
	}
	return out
}

// Cell returns the raw byte at row/col.
func (t *Terminal) Cell(row, col int) byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf[row*t.cols+col]
}

// Size returns the current screen size.
func (t *Terminal) Size() (rows, cols int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rows, t.cols
}

// Cursor returns the cursor position.
func (t *Terminal) Cursor() (row, col int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cursor / t.cols, t.cursor % t.cols
}

// KeyboardLocked reports whether the keyboard is locked (including the
// error state).
func (t *Terminal) KeyboardLocked() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.kbLocked || t.errState
}

// ReadPending returns the pending read command (0x42, 0x52) or 0.
func (t *Terminal) ReadPending() byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.readCmd
}

// Fields returns the format table.
func (t *Terminal) Fields() []FieldInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []FieldInfo
	for _, f := range t.fields {
		out = append(out, FieldInfo{Row: f.start / t.cols,
			Col: f.start % t.cols, Length: f.length, FFW1: f.ffw1,
			FFW2: f.ffw2, Attr: f.attr, MDT: f.mdt,
			FCWs: append([]uint16(nil), f.fcws...)})
	}
	return out
}

// Header returns the SOH header bytes of the current format.
func (t *Terminal) Header() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.header...)
}

// ErrorLine returns the raw Write Error Code text (with attribute bytes)
// and whether the terminal is in the error state.
func (t *Terminal) ErrorLine() ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.errorLine...), t.errState
}

// ErrorCode returns the operator error code of the current error state
// (0 for a host Write Error Code or no error).
func (t *Terminal) ErrorCode() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.errorCode
}

// Records returns how many host records were processed.
func (t *Terminal) Records() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.records
}

// Negatives returns the sense codes of all negative responses sent.
func (t *Terminal) Negatives() []uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]uint32(nil), t.negatives...)
}

// Alarms returns how many times the alarm sounded.
func (t *Terminal) Alarms() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.alarms
}

// MessageLight reports the Message Waiting indicator.
func (t *Terminal) MessageLight() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.msgLight
}

// TelnetCommands returns how many IAC DO/DONT/WILL/WONT the host sent.
func (t *Terminal) TelnetCommands() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.telnetIn
}

// Err returns the error that stopped the reader, if any.
func (t *Terminal) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.loopErr
}
