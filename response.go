// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"fmt"
	"net"
	"strconv"
)

// Response is the terminal's answer to a screen.
type Response struct {
	// AID is the key the operator pressed.
	AID AID

	// Row and Col are the cursor position (0-based) when the key was
	// pressed.
	Row int
	Col int

	// Values holds the Write fields' contents by field name; Bypass
	// fields are never in it. It is nil for keys that don't send field
	// data (Clear, Help, Print, Record Backspace and the synthetic AIDs).
	Values map[string]string

	// ErrorCode is the operator error code the terminal was showing when
	// the operator pressed Help (AID is AIDHelpError), e.g. 5 for 0005.
	ErrorCode int
}

// AID is an attention identifier: which key the operator pressed.
type AID byte

// AID values as the terminal sends them.
const (
	// AIDNone is the answer to a Read Immediate, where no key was pressed.
	AIDNone AID = 0x00

	AIDEnter AID = 0xf1
	AIDPF1   AID = 0x31
	AIDPF2   AID = 0x32
	AIDPF3   AID = 0x33
	AIDPF4   AID = 0x34
	AIDPF5   AID = 0x35
	AIDPF6   AID = 0x36
	AIDPF7   AID = 0x37
	AIDPF8   AID = 0x38
	AIDPF9   AID = 0x39
	AIDPF10  AID = 0x3a
	AIDPF11  AID = 0x3b
	AIDPF12  AID = 0x3c
	AIDPF13  AID = 0xb1
	AIDPF14  AID = 0xb2
	AIDPF15  AID = 0xb3
	AIDPF16  AID = 0xb4
	AIDPF17  AID = 0xb5
	AIDPF18  AID = 0xb6
	AIDPF19  AID = 0xb7
	AIDPF20  AID = 0xb8
	AIDPF21  AID = 0xb9
	AIDPF22  AID = 0xba
	AIDPF23  AID = 0xbb
	AIDPF24  AID = 0xbc
	AIDClear AID = 0xbd
	AIDHelp  AID = 0xf3

	AIDRollDown        AID = 0xf4
	AIDRollUp          AID = 0xf5
	AIDPageUp              = AIDRollDown // Page Up is Roll Down on a 5250
	AIDPageDown            = AIDRollUp
	AIDPrint           AID = 0xf6
	AIDRecordBackspace AID = 0xf8
)

// Synthetic AIDs. The terminal reports these keys with flags in the record
// header instead of an AID byte; the library turns them into AIDs so they
// can be handled like any other key. The values are below 0x31, where no
// real AID exists, so they can never collide with one.
const (
	AIDSysReq      AID = 0x01 // System Request
	AIDAttn        AID = 0x02 // Attention
	AIDHelpError   AID = 0x03 // Help in error state; see Response.ErrorCode
	AIDTestRequest AID = 0x04 // Test Request
)

// noDataAID reports whether a key never comes with field data.
func noDataAID(aid AID) bool {
	switch aid {
	case AIDClear, AIDHelp, AIDPrint, AIDRecordBackspace, AIDSysReq,
		AIDAttn, AIDHelpError, AIDTestRequest:
		return true
	}
	return false
}

// knownAID reports whether b is an AID byte a terminal sends after a
// key press (Read Immediate's 0x00 is not included).
func knownAID(b byte) bool {
	switch {
	case b >= 0x31 && b <= 0x3c, b >= 0xb1 && b <= 0xbd:
		return true
	}
	switch AID(b) {
	case AIDEnter, AIDHelp, AIDRollDown, AIDRollUp, AIDPrint,
		AIDRecordBackspace:
		return true
	}
	return false
}

// AIDtoString returns a printable name for an AID.
func AIDtoString(aid AID) string {
	switch {
	case aid >= AIDPF1 && aid <= AIDPF12:
		return "PF" + strconv.Itoa(int(aid-AIDPF1)+1)
	case aid >= AIDPF13 && aid <= AIDPF24:
		return "PF" + strconv.Itoa(int(aid-AIDPF13)+13)
	}
	switch aid {
	case AIDNone:
		return "[none]"
	case AIDEnter:
		return "Enter"
	case AIDClear:
		return "Clear"
	case AIDHelp:
		return "Help"
	case AIDRollDown:
		return "Roll Down"
	case AIDRollUp:
		return "Roll Up"
	case AIDPrint:
		return "Print"
	case AIDRecordBackspace:
		return "Record Backspace"
	case AIDSysReq:
		return "SysReq"
	case AIDAttn:
		return "Attn"
	case AIDHelpError:
		return "Help (error)"
	case AIDTestRequest:
		return "Test Request"
	}
	return "[unknown]"
}

// NegativeResponseError is returned when the terminal rejected a data
// stream. Sense is the 4 byte sense code, e.g. 0x10050122 for a bad
// row/column address.
//
// The terminal sends the rejection as an inbound record, so it reaches
// whichever goroutine reads next, which is not necessarily the one that
// sent the bad data. When a background goroutine writes NoClear updates
// while another waits in ShowScreenOpts, a rejected update surfaces in the
// waiting call. The screen that call sent is still in place, so a caller
// that knows it runs such updates can treat this error as non-fatal: log
// it and show the screen again.
type NegativeResponseError struct {
	Sense uint32
}

var senseText = map[uint32]string{
	0x10030101: "invalid command",
	0x10030105: "invalid clear unit alternate parameter",
	0x10050121: "data stream ended early",
	0x10050122: "invalid row/column address",
	0x10050123: "repeat to address before current address",
	0x10050125: "invalid field length",
	0x10050126: "field start address not ascending",
	0x10050127: "invalid restore data",
	0x10050128: "field extends past end of screen",
	0x10050129: "format table overflow",
	0x1005012a: "data past end of screen",
	0x1005012b: "invalid start of header length",
	0x1005012c: "invalid roll parameter",
	0x10050130: "invalid field attribute",
}

func (e *NegativeResponseError) Error() string {
	msg := fmt.Sprintf("5250 negative response %08X", e.Sense)
	if t, ok := senseText[e.Sense]; ok {
		msg += ": " + t
	}
	return msg + " (the terminal rejected a data stream sent earlier on " +
		"this connection, possibly by another goroutine)"
}

// readResponse waits for the operator's answer to a screen. Records that
// aren't answers (a Cancel Invite acknowledgement, an empty no-op, a stray
// reply to some earlier command) are skipped. Each record is consumed
// completely, so nothing is left over to confuse the next read.
func readResponse(conn net.Conn, lay *layout, cp Codepage) (Response, error) {
	for {
		rec, err := ReadRecord(conn)
		if err != nil {
			return Response{}, err
		}
		resp, ok, err := parseResponse(rec, lay, cp)
		if ok && err == nil {
			setReadPending(conn, false)
		}
		if err != nil || ok {
			return resp, err
		}
		if tracing() {
			debug(fmt.Sprintf("skipping record with opcode %02x",
				rec.Opcode))
		}
	}
}

// parseResponse interprets one inbound record. ok is false for records
// that aren't an answer to a read.
//
// Header flags come first: a negative response (ERR) is an error, and
// System Request, Attention, Test Request and Help in error state arrive as
// flags with no AID byte. Everything else is a normal AID record,
//
//	row col AID [field data]
//
// with a 1-based cursor position. Normal answers use opcode Put/Get; Print
// and Record Backspace come as no-op records on some clients, so those are
// accepted too if they hold a valid AID.
func parseResponse(rec Record, lay *layout, cp Codepage) (Response, bool,
	error) {

	switch {
	case rec.Flags&FlagERR != 0:
		var sense uint32
		for i := 0; i < 4; i++ {
			sense <<= 8
			if i < len(rec.Data) {
				sense |= uint32(rec.Data[i])
			}
		}
		return Response{}, true, &NegativeResponseError{Sense: sense}
	case rec.Flags&FlagSRQ != 0:
		return Response{AID: AIDSysReq}, true, nil
	case rec.Flags&FlagATN != 0:
		return Response{AID: AIDAttn}, true, nil
	case rec.Flags&FlagHLP != 0:
		return Response{AID: AIDHelpError,
			ErrorCode: errorCode(rec.Data)}, true, nil
	case rec.Flags&FlagTRQ != 0:
		return Response{AID: AIDTestRequest}, true, nil
	}

	d := rec.Data
	switch rec.Opcode {
	case OpPutGet, OpInvite:
		// Only real AIDs answer a read. 0x00 is a Read Immediate answer,
		// which only ReadImmediate expects; arriving anywhere else it is a
		// late reply to an earlier request and doesn't match the current
		// screen. 0x01-0x04, used for the synthetic AIDs, and other
		// unknown values aren't answers either.
		if len(d) < 3 || !knownAID(d[2]) {
			return Response{}, false, nil
		}
	case OpNoOp:
		if len(d) < 3 || !knownAID(d[2]) {
			return Response{}, false, nil
		}
	default:
		return Response{}, false, nil
	}

	resp := Response{
		AID: AID(d[2]),
		Row: max(int(d[0])-1, 0),
		Col: max(int(d[1])-1, 0),
	}
	if noDataAID(resp.AID) {
		return resp, true, nil
	}
	resp.Values = parseFields(d[3:], lay, cp)
	return resp, true, nil
}

// errorCode decodes the 2 byte error code of a Help-in-error record. It is
// packed decimal (00 05 = 0005); if a client sends plain binary instead,
// that is used.
func errorCode(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	v := int(b[0])<<8 | int(b[1])
	bcd := 0
	for shift := 12; shift >= 0; shift -= 4 {
		digit := (v >> shift) & 0x0f
		if digit > 9 {
			return v
		}
		bcd = bcd*10 + digit
	}
	return bcd
}

// parseFields decodes the field data of an AID record. There are two
// formats:
//
//   - Read MDT Fields: for every modified field, SBA (0x11) row col and the
//     data, trailing nulls stripped. The address is the field's first data
//     cell. 0x11 can't appear inside field data, so it reliably separates
//     the fields.
//   - Read Input Fields / Read Immediate: all input fields back to back in
//     screen order, each at full length (a signed field without its sign
//     cell), no addresses.
//
// The first byte tells them apart, since field data never contains 0x11.
// Data for addresses that aren't in the layout is ignored, and so is the
// data of Bypass fields.
func parseFields(d []byte, lay *layout, cp Codepage) map[string]string {
	values := make(map[string]string)
	if lay == nil || len(d) == 0 {
		return values
	}

	if d[0] != OrderSBA {
		return parseInputFields(d, lay, cp)
	}

	for len(d) >= 3 && d[0] == OrderSBA {
		row, col := int(d[1])-1, int(d[2])-1
		d = d[3:]
		end := 0
		for end < len(d) && d[end] != OrderSBA {
			end++
		}
		data := d[:end]
		d = d[end:]
		idx, ok := lay.byAddr[row*lay.cols+col]
		if !ok {
			if tracing() {
				debug(fmt.Sprintf("data for unknown field at row %d "+
					"col %d", row, col))
			}
			continue
		}
		f := lay.inputs[idx]
		if f.bypass {
			continue // protected; its MDT is off, but don't trust that
		}
		values[f.name] = decodeValue(data, f, cp)
	}
	return values
}

// parseInputFields decodes the Read Input Fields / Read Immediate format:
// every input field at full length, back to back, no addresses.
//
// Signed numeric fields are sent in one of two ways. The manual (GA21-9247)
// says the sign cell is not sent, so such a field contributes length-1
// bytes, with a negative value marked by a 0xD zone on the last digit;
// real displays and ibm3486 do that. tn5250 (and web5250, which follows it)
// send length bytes instead: the length-1 data cells followed by the last
// digit once more, carrying the sign zone. The total size of the data tells
// which one arrived; when it matches neither, the manual's layout is used.
func parseInputFields(d []byte, lay *layout, cp Codepage) map[string]string {
	values := make(map[string]string)
	full, signed := 0, 0
	for _, f := range lay.inputs {
		full += f.length
		if f.signed {
			signed++
		}
	}
	extraSignByte := signed > 0 && len(d) == full

	for _, f := range lay.inputs {
		if len(d) == 0 {
			break
		}
		n := f.length
		if f.signed && !extraSignByte {
			n--
		}
		n = min(n, len(d))
		raw := d[:n]
		d = d[n:]
		if f.signed && extraSignByte && n >= 2 {
			// Drop the plain copy of the last digit and keep the
			// sign-carrying one: data[0..n-3], then data[n-1].
			raw = append(append([]byte(nil), raw[:n-2]...), raw[n-1])
		}
		// A bypass field's data has been consumed above, which keeps the
		// fields after it in step, but it is not a value.
		if !f.bypass {
			values[f.name] = decodeValue(raw, f, cp)
		}
	}
	return values
}

// decodeValue turns one field's bytes into its value. Numeric fields
// report a negative number by setting the zone (high nibble) of the last
// digit to 0xD instead of 0xF; that is turned back into a digit and a
// leading minus sign.
func decodeValue(raw []byte, f inputField, cp Codepage) string {
	neg := false
	if f.numeric && len(raw) > 0 {
		last := raw[len(raw)-1]
		if last&0xf0 == 0xd0 && last&0x0f <= 9 {
			neg = true
			raw = append([]byte(nil), raw...)
			raw[len(raw)-1] = 0xf0 | last&0x0f
		}
	}
	v := trimValue(cp.Decode(raw), f.keepSpaces)
	if neg {
		v = "-" + v
	}
	return v
}
