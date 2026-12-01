// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"fmt"
	"net"
)

// The functions in this file send a single 5250 command and, where the
// command has an answer, wait for it. Those that read must not be used
// while another goroutine is waiting in ShowScreenOpts on the same
// connection: whichever reader gets there first takes the record.

// ReadImmediate asks the terminal for the current contents of the input
// fields without waiting for a key, e.g. to save what the operator has
// typed so far. screen and opts (AltScreen, Codepage) must describe the
// screen currently shown, because the answer carries the fields without
// addresses, in screen order. The Response has AID AIDNone and the cursor
// position.
//
// Per the manual (GA21-9247) Read Immediate leaves the keyboard, the
// indicators and any queued read alone. tn5250 and the clients derived from
// it lock the keyboard after answering, while the queued read survives. So
// when a read sent by ShowScreenOpts is still outstanding (for example
// after its read deadline expired, see WaitResponse), ReadImmediate follows
// up with a Write To Display that only unlocks the keyboard without moving
// the cursor, so the operator can still answer that read.
//
// The terminal only includes field data when its master MDT is on. The
// manual says the MDT bits this library sets in every input field's FFW
// turn it on, but some emulators (tn5250, web5250) only set it once the
// operator has typed something, so with those Values is empty until then.
func ReadImmediate(conn net.Conn, screen Screen, opts ScreenOpts) (Response,
	error) {

	cp := cpOrDefault(opts.Codepage)
	lay, err := screenLayout(screen, opts, cp)
	if err != nil {
		return Response{}, err
	}

	var b Builder
	b.ReadImmediate()
	if err := sendRecord(conn, 0, OpReadImmediate, b.Bytes()); err != nil {
		return Response{}, err
	}
	for {
		rec, err := ReadRecord(conn)
		if err != nil {
			return Response{}, err
		}
		isPut := rec.Opcode == OpPutGet || rec.Opcode == OpReadImmediate
		if rec.Flags == 0 && isPut && len(rec.Data) >= 3 &&
			rec.Data[2] == byte(AIDNone) {
			resp := Response{
				AID:    AIDNone,
				Row:    max(int(rec.Data[0])-1, 0),
				Col:    max(int(rec.Data[1])-1, 0),
				Values: parseFields(rec.Data[3:], lay, cp),
			}
			if readIsPending(conn) {
				// tn5250-based clients lock the keyboard after answering a
				// Read Immediate, though the manual says the display state
				// is not affected. The read the library queued earlier is
				// still pending, so unlock again for it: CC2 0x08 is
				// ignored by a display whose keyboard is already unlocked.
				// 0x40 keeps the unlock from moving the cursor: tn5250
				// defines it as TN5250_SESSION_CTL_IC_ULOCK (lib5250
				// session.h:74, honoured in session.c:1007-1010), while
				// GA21-9247 (p.89) still marks that bit reserved.
				var u Builder
				u.WriteToDisplay(CC1None, CC2Unlock|CC2NoICOnUnlock)
				if err := sendRecord(conn, 0, OpOutputOnly,
					u.Bytes()); err != nil {
					return resp, err
				}
			}
			return resp, nil
		}
		resp, ok, err := parseResponse(rec, lay, cp)
		if ok && err == nil {
			setReadPending(conn, false)
		}
		if err != nil || ok {
			// The operator beat us to it with a real key.
			return resp, err
		}
	}
}

// waitReply reads records until one without header flags arrives that
// want accepts. A negative response is returned as an error. Anything else
// is skipped and lost: AID records from keys the operator pressed in the
// meantime (the read they answered is gone anyway), acknowledgements, and
// replies meant for some other request.
func waitReply(conn net.Conn, want func(Record) bool) (Record, error) {
	for {
		rec, err := ReadRecord(conn)
		if err != nil {
			return Record{}, err
		}
		if rec.Flags&FlagERR != 0 {
			_, _, err := parseResponse(rec, nil, defaultCodepage)
			return rec, err
		}
		if rec.Flags == 0 && want(rec) {
			return rec, nil
		}
		if tracing() {
			debug(fmt.Sprintf("waiting for reply, skipped record "+
				"%02x/%02x", rec.Flags, rec.Opcode))
		}
	}
}

// ReadScreen returns the terminal's screen buffer: one byte per cell, row
// by row, attribute bytes included and text still in EBCDIC. AID records
// that arrive before the answer are skipped.
func ReadScreen(conn net.Conn) ([]byte, error) {
	var b Builder
	b.ReadScreen()
	if err := sendRecord(conn, 0, OpReadScreen, b.Bytes()); err != nil {
		return nil, err
	}
	// The answer comes as a Read Screen record, or (tn5250 and web5250) as
	// a no-op record. A no-op record is only taken as the answer when it is
	// exactly one screen long, so a Print or Record Backspace AID, which
	// some clients also send as no-op records, is never mistaken for it.
	rec, err := waitReply(conn, func(r Record) bool {
		if r.Opcode == OpReadScreen {
			return true
		}
		n := len(r.Data)
		return r.Opcode == OpNoOp && (n == 24*80 || n == 27*132)
	})
	if err != nil {
		return nil, err
	}
	return rec.Data, nil
}

// SaveScreen asks the terminal for a copy of its complete state (screen,
// fields, cursor, pending read) and returns it as an opaque blob for
// RestoreScreen. AID records that arrive before the answer are skipped.
func SaveScreen(conn net.Conn) ([]byte, error) {
	var b Builder
	b.SaveScreen()
	if err := sendRecord(conn, 0, OpSaveScreen, b.Bytes()); err != nil {
		return nil, err
	}
	rec, err := waitReply(conn, func(r Record) bool {
		return r.Opcode == OpSaveScreen
	})
	if err != nil {
		return nil, err
	}
	return rec.Data, nil
}

// RestoreScreen puts back a state saved with SaveScreen. The data is sent
// unchanged; it already starts with the Restore Screen command.
func RestoreScreen(conn net.Conn, saved []byte) error {
	return sendRecord(conn, 0, OpRestoreScreen, saved)
}

// WriteErrorLine shows text on the terminal's error line (the last row)
// with Write Error Code. The text is shown in high intensity and cut to 77
// cells, so the line never reaches the last column of an 80 column screen.
// The keyboard locks until the operator presses Reset, which also restores
// the line underneath; a pending read stays pending. If the operator
// presses Help instead, the next read returns AIDHelpError.
func WriteErrorLine(conn net.Conn, text string, cp Codepage) error {
	enc, _ := encodeCells(cpOrDefault(cp), text, 77)
	data := make([]byte, 0, len(enc)+2)
	data = append(data, 0x22) // white / high intensity
	data = append(data, enc...)
	data = append(data, 0x20) // back to normal
	var b Builder
	b.WriteErrorCode(data)
	return sendRecord(conn, 0, OpOutputOnly, b.Bytes())
}

// SetMessageLight turns the terminal's Message Waiting indicator on or off.
func SetMessageLight(conn net.Conn, on bool) error {
	op := OpMessageOff
	if on {
		op = OpMessageOn
	}
	return sendRecord(conn, 0, op, nil)
}

// SoundAlarm beeps the terminal. Nothing else changes: it is an empty
// Write To Display with only the alarm bit set.
func SoundAlarm(conn net.Conn) error {
	var b Builder
	b.WriteToDisplay(CC1None, CC2Alarm)
	return sendRecord(conn, 0, OpOutputOnly, b.Bytes())
}
