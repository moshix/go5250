// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
)

// Telnet protocol bytes.
const (
	tnSE   = 0xf0
	tnNOP  = 0xf1
	tnEOR  = 0xef
	tnSB   = 0xfa
	tnWILL = 0xfb
	tnWONT = 0xfc
	tnDO   = 0xfd
	tnDONT = 0xfe
	tnIAC  = 0xff
)

// GDS record opcodes (RFC 1205). Pass these to SendRecord; ReadRecord
// reports them in Record.Opcode.
const (
	OpNoOp          byte = 0x00
	OpInvite        byte = 0x01
	OpOutputOnly    byte = 0x02
	OpPutGet        byte = 0x03
	OpSaveScreen    byte = 0x04
	OpRestoreScreen byte = 0x05
	OpReadImmediate byte = 0x06
	OpReadScreen    byte = 0x08
	OpCancelInvite  byte = 0x0a
	OpMessageOn     byte = 0x0b
	OpMessageOff    byte = 0x0c
)

// GDS record header flags (byte 7 of the record).
const (
	FlagERR byte = 0x80 // negative response; data is a 4 byte sense code
	FlagATN byte = 0x40 // operator pressed Attention
	FlagSRQ byte = 0x04 // operator pressed System Request
	FlagTRQ byte = 0x02 // operator pressed Test Request
	FlagHLP byte = 0x01 // Help pressed in error state; data is the error code
)

// gdsHeaderLen is the size of the fixed header plus the 4 byte variable
// header we always send: length(2) 12A0(2) flow type(2) varlen(1) flags(1)
// reserved(1) opcode(1).
const gdsHeaderLen = 10

// maxRecordLen is the largest record the 16 bit length field can describe.
const maxRecordLen = 0xffff

// Record is one 5250 GDS record with the telnet framing and the header
// removed.
type Record struct {
	Flags  byte   // FlagERR, FlagATN, ... (0 for an ordinary record)
	Opcode byte   // OpPutGet, OpSaveScreen, ...
	Data   []byte // 5250 data following the variable header
}

// buildRecord wraps data in a GDS header, doubles every IAC byte and appends
// IAC EOR. The length field counts the header and data before doubling, so
// the escaping is applied last.
func buildRecord(flags, opcode byte, data []byte) ([]byte, error) {
	length := gdsHeaderLen + len(data)
	if length > maxRecordLen {
		return nil, fmt.Errorf("go5250: record of %d bytes exceeds the "+
			"5250 maximum of %d", length, maxRecordLen)
	}
	hdr := [gdsHeaderLen]byte{
		byte(length >> 8), byte(length),
		0x12, 0xa0, // GDS record type
		0x00, 0x00, // flow type: display
		0x04, // variable header length
		flags,
		0x00, // reserved
		opcode,
	}

	out := make([]byte, 0, length+length/16+2)
	out = appendEscaped(out, hdr[:])
	out = appendEscaped(out, data)
	return append(out, tnIAC, tnEOR), nil
}

// appendEscaped appends b to out, doubling each 0xFF so the telnet layer
// does not mistake data for a command.
func appendEscaped(out, b []byte) []byte {
	for _, c := range b {
		out = append(out, c)
		if c == tnIAC {
			out = append(out, tnIAC)
		}
	}
	return out
}

// parseRecord splits an unescaped record into header fields and data. The
// record length field is only checked loosely: IAC EOR delimits the record,
// so a client that gets the length slightly wrong is tolerated.
func parseRecord(b []byte) (Record, error) {
	if len(b) < 7 {
		return Record{}, fmt.Errorf("%w: short record (%d bytes)",
			ErrTelnetError, len(b))
	}
	if b[2] != 0x12 || b[3] != 0xa0 {
		return Record{}, fmt.Errorf("%w: not a GDS record (type %02x%02x)",
			ErrTelnetError, b[2], b[3])
	}
	// Data starts at 6 + variable header length; the variable header holds
	// at least the flags, a reserved byte and the opcode.
	varlen := int(b[6])
	if varlen < 4 || 6+varlen > len(b) {
		return Record{}, fmt.Errorf("%w: bad variable header length %d",
			ErrTelnetError, varlen)
	}
	if n := int(b[0])<<8 | int(b[1]); n != len(b) && tracing() {
		debug(fmt.Sprintf("record length field %d, actual %d", n, len(b)))
	}
	return Record{Flags: b[7], Opcode: b[9], Data: b[6+varlen:]}, nil
}

// Telnet tokenizer states.
const (
	tsData = iota
	tsIAC
	tsVerb
	tsSB
	tsSBIAC
)

// Kinds of things the tokenizer produces.
const (
	evData = iota // one data byte (IAC IAC already collapsed)
	evEOR         // IAC EOR
	evVerb        // IAC DO/DONT/WILL/WONT <option>
	evSB          // IAC SB ... IAC SE, payload without the framing
	evCmd         // any other two byte IAC command (NOP, GA, ...)
)

type tnEvent struct {
	kind int
	b    byte   // data byte, or the command byte for evCmd
	verb byte   // for evVerb
	opt  byte   // for evVerb
	sb   []byte // for evSB
}

// connState is what the library remembers about one connection between
// calls. Reads are buffered here so that a read deadline expiring in the
// middle of a record (or in the middle of an IAC sequence) loses nothing:
// the next read continues exactly where the previous one stopped.
type connState struct {
	// wmu makes each record a single uninterrupted conn.Write, so a
	// background goroutine can refresh the screen while another goroutine
	// is blocked reading.
	wmu sync.Mutex

	// readPending is true while the terminal holds a Read MDT Fields the
	// library sent and no answer to it has arrived yet.
	readPending atomic.Bool

	// rmu serializes readers; everything below is guarded by it.
	rmu sync.Mutex

	rbuf [4096]byte
	raw  []byte // bytes read from the connection, not yet tokenized
	pos  int    // next unprocessed byte in raw

	tstate int
	verb   byte
	sb     []byte
	sbOver bool // the current subnegotiation exceeded maxSBLen

	rec     []byte // data bytes of the record being assembled
	discard bool   // record exceeded maxRecordLen; drop it up to the EOR
}

// maxSBLen bounds a telnet subnegotiation. The longest legitimate one is a
// NEW-ENVIRON IS reply with a handful of short variables; anything longer is
// dropped so a misbehaving client can't make us buffer without limit.
const maxSBLen = 1024

var connStates sync.Map // net.Conn -> *connState

// stateFor returns the state for conn, creating it on first use.
func stateFor(conn net.Conn) *connState {
	if st, ok := connStates.Load(conn); ok {
		return st.(*connState)
	}
	st, _ := connStates.LoadOrStore(conn, &connState{})
	return st.(*connState)
}

// Forget discards everything the library remembers about conn: buffered,
// not yet consumed input and the write lock.
//
// The library keeps that state from NegotiateTelnet until one of these
// happens: a read or write on conn fails with anything but a timeout,
// UnNegotiateTelnet is called, RunTransactions returns, or Forget is
// called. A program that doesn't use RunTransactions should call Forget
// when it is done with a connection, typically next to conn.Close:
//
//	defer go5250.Forget(conn)
//	defer conn.Close()
//
// Otherwise the state of every connection that ended without an I/O error
// stays in memory for the life of the program. Do not call Forget while
// another goroutine is still using conn.
func Forget(conn net.Conn) {
	connStates.Delete(conn)
}

// step feeds one byte through the telnet state machine. It returns an event
// when the byte completes one.
func (st *connState) step(c byte) (tnEvent, bool) {
	switch st.tstate {
	case tsData:
		if c == tnIAC {
			st.tstate = tsIAC
			return tnEvent{}, false
		}
		return tnEvent{kind: evData, b: c}, true

	case tsIAC:
		switch c {
		case tnIAC:
			st.tstate = tsData
			return tnEvent{kind: evData, b: tnIAC}, true
		case tnEOR:
			st.tstate = tsData
			return tnEvent{kind: evEOR}, true
		case tnDO, tnDONT, tnWILL, tnWONT:
			st.verb = c
			st.tstate = tsVerb
			return tnEvent{}, false
		case tnSB:
			st.sb = st.sb[:0]
			st.sbOver = false
			st.tstate = tsSB
			return tnEvent{}, false
		default:
			st.tstate = tsData
			return tnEvent{kind: evCmd, b: c}, true
		}

	case tsVerb:
		st.tstate = tsData
		return tnEvent{kind: evVerb, verb: st.verb, opt: c}, true

	case tsSB:
		if c == tnIAC {
			st.tstate = tsSBIAC
		} else {
			st.sbAppend(c)
		}
		return tnEvent{}, false

	case tsSBIAC:
		switch c {
		case tnIAC:
			st.sbAppend(tnIAC)
			st.tstate = tsSB
		case tnSE:
			st.tstate = tsData
			if st.sbOver {
				// Too long to be anything we asked for: drop it whole.
				st.sbOver = false
				return tnEvent{}, false
			}
			payload := append([]byte(nil), st.sb...)
			return tnEvent{kind: evSB, sb: payload}, true
		default:
			// IAC followed by something other than IAC/SE inside a
			// subnegotiation is a protocol error; keep collecting rather
			// than lose sync.
			st.tstate = tsSB
		}
		return tnEvent{}, false
	}
	st.tstate = tsData
	return tnEvent{}, false
}

// sbAppend collects one subnegotiation byte, up to maxSBLen.
func (st *connState) sbAppend(c byte) {
	if len(st.sb) >= maxSBLen {
		st.sbOver = true
		return
	}
	st.sb = append(st.sb, c)
}

// fill reads more bytes from conn into the raw buffer. It must only be
// called when the buffer is used up.
func (st *connState) fill(conn net.Conn) (int, error) {
	n, err := conn.Read(st.rbuf[:])
	st.raw = st.rbuf[:n]
	st.pos = 0
	return n, err
}

// connGone reports whether a read or write error is permanent. Only a
// timeout (an expired deadline) leaves the connection usable; after any
// other error net.Conn makes no promise that further I/O works, so the
// library's state for it is dropped.
func connGone(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	return true
}

// readRawRecord returns the next complete record (unescaped, header
// included). Telnet commands that show up between or inside records are
// dropped. If the read fails, everything received so far stays buffered for
// the next call.
func readRawRecord(conn net.Conn) ([]byte, error) {
	st := stateFor(conn)
	st.rmu.Lock()
	defer st.rmu.Unlock()

	for {
		for st.pos < len(st.raw) {
			c := st.raw[st.pos]
			st.pos++
			ev, ok := st.step(c)
			if !ok {
				continue
			}
			switch ev.kind {
			case evData:
				// A record can't be longer than its 16 bit length field
				// allows. Past that, stop buffering and throw the rest of
				// it away up to the EOR, then report the error.
				if st.discard {
					continue
				}
				if len(st.rec) >= maxRecordLen {
					st.discard = true
					st.rec = nil
					continue
				}
				st.rec = append(st.rec, ev.b)
			case evEOR:
				if st.discard {
					st.discard = false
					return nil, fmt.Errorf("%w: record longer than %d "+
						"bytes discarded", ErrTelnetError, maxRecordLen)
				}
				if len(st.rec) == 0 {
					continue // empty record, nothing to report
				}
				rec := st.rec
				st.rec = nil
				if tracing() {
					debug(fmt.Sprintf("received record: %x", rec))
				}
				return rec, nil
			case evVerb:
				if tracing() {
					debug(fmt.Sprintf("ignoring telnet %02x %02x in data",
						ev.verb, ev.opt))
				}
			case evSB:
				if tracing() {
					debug(fmt.Sprintf("ignoring telnet subnegotiation %x",
						ev.sb))
				}
			}
		}

		n, err := st.fill(conn)
		if err != nil {
			if n > 0 {
				// Process what arrived before the error first; the error
				// will come back on the next read if it is permanent.
				continue
			}
			if connGone(err) {
				Forget(conn)
			}
			return nil, err
		}
	}
}

// ReadRecord reads the next GDS record from conn. It is the low level
// counterpart of SendRecord, for data streams the higher level functions
// don't cover. It must not be called while another goroutine is reading
// from the same connection (for example inside ShowScreenOpts), because
// whichever reader runs first gets the record.
func ReadRecord(conn net.Conn) (Record, error) {
	raw, err := readRawRecord(conn)
	if err != nil {
		return Record{}, err
	}
	return parseRecord(raw)
}

// writeRaw sends bytes as a single write. Once a connection has state
// (NegotiateTelnet creates it) the write happens under its write lock, so
// records from different goroutines never interleave. Writing never
// creates state, so a connection the caller has already dropped with
// Forget doesn't come back into the registry. A permanent write error
// drops the state.
func writeRaw(conn net.Conn, b []byte) error {
	v, ok := connStates.Load(conn)
	if !ok {
		_, err := conn.Write(b)
		return err
	}
	st := v.(*connState)
	st.wmu.Lock()
	_, err := conn.Write(b)
	st.wmu.Unlock()
	if err != nil && connGone(err) {
		Forget(conn)
	}
	return err
}

// setReadPending records whether a read is outstanding on conn. It does
// nothing for a connection without state.
func setReadPending(conn net.Conn, pending bool) {
	if v, ok := connStates.Load(conn); ok {
		v.(*connState).readPending.Store(pending)
	}
}

// readIsPending reports whether the library left a read outstanding.
func readIsPending(conn net.Conn) bool {
	v, ok := connStates.Load(conn)
	return ok && v.(*connState).readPending.Load()
}

// sendRecord frames and sends one record.
func sendRecord(conn net.Conn, flags, opcode byte, data []byte) error {
	rec, err := buildRecord(flags, opcode, data)
	if err != nil {
		return err
	}
	if tracing() {
		debug(fmt.Sprintf("sending record: %x", rec))
	}
	return writeRaw(conn, rec)
}

// SendRecord sends data as one GDS record with the given opcode (OpPutGet,
// OpOutputOnly, ...) and no header flags. data is the 5250 data stream that
// follows the header, normally starting with ESC (0x04) and a command; see
// Builder. IAC doubling and the IAC EOR framing are done here. The record is
// written with a single Write, under the connection's write lock once
// NegotiateTelnet has run, so it is safe to call from several goroutines.
func SendRecord(conn net.Conn, opcode byte, data []byte) error {
	return sendRecord(conn, 0, opcode, data)
}
