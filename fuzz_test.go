package go5250

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

func FuzzParseRecord(f *testing.F) {
	for _, seed := range [][]byte{
		{0x00, 0x0a, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x00, 0x00, 0x0b},
		{0x00, 0x0d, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x00, 0x00, 0x03, 1, 1,
			0xf1},
		{0x00, 0x0e, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x80, 0x00, 0x00, 0x10,
			0x05, 0x01, 0x22},
		{0x00, 0x05, 0x12},
		{0x00, 0x0a, 0x12, 0xa0, 0x00, 0x00, 0xff, 0x00},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		rec, err := parseRecord(b)
		if err == nil && len(rec.Data) > len(b) {
			t.Fatalf("data longer than record")
		}
	})
}

func FuzzParseResponse(f *testing.F) {
	lay := testLayout(f, respScreen)
	f.Add(byte(0), OpPutGet, []byte{5, 10, 0xf1, 0x11, 1, 8, 0xc1, 0x11,
		3, 0x0c, 0xf1, 0xd2})
	f.Add(byte(0), OpPutGet, []byte{1, 1, 0x00, 0xc1, 0xc2, 0xc3})
	f.Add(FlagERR, OpNoOp, []byte{0x10, 0x05})
	f.Add(FlagHLP, OpNoOp, []byte{0x00, 0x05})
	f.Add(byte(0), OpNoOp, []byte{1, 1, 0xf6})
	f.Add(byte(0), OpPutGet, []byte{0, 0, 0x11, 0x11, 0x11})
	// The same fields with a bypass field in between, whose value must
	// never come back.
	bypassLay := testLayout(f, append(append(Screen{}, respScreen...),
		Field{Row: 3, Col: 0, Bypass: true, Name: "prot", Length: 5}))
	f.Fuzz(func(t *testing.T, flags, op byte, data []byte) {
		rec := Record{Flags: flags, Opcode: op, Data: data}
		resp, ok, err := parseResponse(rec, lay, defaultCodepage)
		if !ok && err != nil {
			t.Fatal("error without an answer")
		}
		if resp.Row < 0 || resp.Col < 0 {
			t.Fatalf("negative cursor %+v", resp)
		}
		resp, _, _ = parseResponse(rec, bypassLay, defaultCodepage)
		if _, has := resp.Values["prot"]; has {
			t.Fatalf("bypass field returned: %+v", resp.Values)
		}
	})
}

func FuzzParseEnviron(f *testing.F) {
	f.Add([]byte("\x00USER\x01BOB\x03DEVNAME\x01QPADEV0001"))
	f.Add([]byte("\x03IBMX\x01a\x02\x01b\x00"))
	f.Add([]byte("\x02\x02\x02"))
	f.Add([]byte{0x00, 0x01, 0x00, 0x01})
	f.Fuzz(func(t *testing.T, b []byte) {
		m := map[string]string{}
		parseEnviron(b, m)
		for k := range m {
			if k == "" {
				t.Fatal("empty name stored")
			}
		}
	})
}

// FuzzTokenizer feeds the stateful telnet tokenizer through a pipe in
// chunks. A framed record surrounded by telnet commands must come back
// intact however it is split; arbitrary bytes must never make it panic or
// hand back a record longer than the 5250 maximum.
func FuzzTokenizer(f *testing.F) {
	f.Add([]byte{0x04, 0x52, 0x00, 0x00}, []byte{}, uint8(1), false)
	f.Add([]byte{0xff, 0xff, 0x11, 0xff}, []byte{0xff, 0xf1}, uint8(3), false)
	f.Add([]byte{}, []byte{0xff, 0xfa, 0x27, 0xff, 0xff, 0xff, 0xf0, 0x01,
		0xff, 0xef}, uint8(2), true)
	f.Add([]byte{}, []byte{0xff, 0xef, 0xff, 0xef, 0x00, 0xff}, uint8(0),
		true)
	f.Fuzz(func(t *testing.T, payload, noise []byte, chunk uint8,
		raw bool) {

		server, client := net.Pipe()
		defer func() {
			server.Close()
			client.Close()
			Forget(server)
		}()
		var stream []byte
		if raw {
			stream = noise
		} else {
			rec, err := buildRecord(0, OpPutGet, payload)
			if err != nil {
				return
			}
			// Telnet commands that must be filtered out: a NOP, a verb
			// and a subnegotiation, before and inside the record.
			stream = append(stream, tnIAC, tnNOP, tnIAC, tnDO, 0x06)
			// Insert at a byte boundary of the escaped stream, never
			// between the two bytes of a doubled IAC.
			mid := 0
			for mid < len(rec)/2 {
				if rec[mid] == tnIAC {
					mid++
				}
				mid++
			}
			stream = append(stream, rec[:mid]...)
			stream = append(stream, tnIAC, tnSB, 0x18, 0x00, 'X', tnIAC,
				tnSE)
			stream = append(stream, rec[mid:]...)
		}
		step := int(chunk%16) + 1
		go func() {
			for i := 0; i < len(stream); i += step {
				if _, err := client.Write(stream[i:min(i+step,
					len(stream))]); err != nil {
					return
				}
			}
			client.Close()
		}()
		server.SetReadDeadline(time.Now().Add(2 * time.Second))
		if !raw {
			got, err := ReadRecord(server)
			if err != nil {
				t.Fatalf("record lost: %v", err)
			}
			if got.Opcode != OpPutGet || !bytes.Equal(got.Data, payload) {
				t.Fatalf("got % x want % x", got.Data, payload)
			}
			return
		}
		for {
			b, err := readRawRecord(server)
			if err != nil {
				return
			}
			if len(b) > maxRecordLen {
				t.Fatalf("record of %d bytes", len(b))
			}
		}
	})
}

// fieldsFromBytes turns fuzz input into a screen: six bytes per field.
func fieldsFromBytes(b []byte) Screen {
	colors := []Color{DefaultColor, Blue, Red, Pink, Green, Turquoise,
		Yellow, White}
	var s Screen
	for i := 0; i+6 <= len(b) && len(s) < 40; i += 6 {
		g := b[i : i+6]
		fl := g[2]
		f := Field{
			Row:           int(g[0] % 28),
			Col:           int(g[1] % 134),
			Write:         fl&0x01 != 0,
			PositionOnly:  fl&0x02 != 0 && fl&0x01 == 0,
			AttributeOnly: fl&0x04 != 0 && fl&0x01 == 0,
			Signed:        fl&0x08 != 0,
			Hidden:        fl&0x10 != 0,
			Intense:       fl&0x20 != 0,
			RightAdjust:   fl&0x40 != 0,
			ZeroFill:      fl&0x80 != 0,
			Length:        int(g[3] % 24),
			Color:         colors[g[5]%8],
			Highlighting:  Highlight([]byte{0, 0xf1, 0xf2, 0xf4, 0xf8}[g[5]%5]),
			Name:          string(rune('a' + i/6%26)),
			Content:       strings.Repeat("Xy-9日", int(g[4]%40)),
			DBCS:          DBCSType(g[3] >> 5 % 5),
			Bypass:        g[4]&0x80 != 0,
		}
		s = append(s, f)
	}
	return s
}

// FuzzBuildScreen builds screens from random fields. Building must never
// panic, and every stream it accepts must be accepted by the fake display
// without a negative response. Bypass fields must arrive without their
// MDT, and the cursor must end up where the screen (or MoveCursor) puts
// it.
func FuzzBuildScreen(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0, 5, 0, 0, 6, 1, 10, 3, 1}, false, false, false,
		false)
	f.Add([]byte{23, 70, 1, 0, 0, 0, 1, 0, 2, 0, 20, 3}, true, false, true,
		false)
	f.Add([]byte{26, 120, 9, 4, 2, 2, 0, 100, 1, 0, 0, 0}, false, true,
		false, false)
	f.Add([]byte{0, 0, 1, 0x40, 9, 0, 3, 0, 1, 0x60, 9, 0}, false, false,
		true, false)
	f.Add([]byte{3, 5, 0, 6, 0x83, 2, 3, 20, 1, 4, 0x02, 0}, true, false,
		false, true)
	f.Add([]byte{1, 1, 1, 0, 0x85, 3, 9, 9, 0, 0, 1, 0}, false, false,
		false, true)
	f.Fuzz(func(t *testing.T, b []byte, noClear, wide, dbcs, move bool) {
		cp := defaultCodepage
		if dbcs && Codepage930() != nil {
			cp = Codepage930()
		}
		var dev DevInfo
		if wide && !noClear {
			dev = &deviceInfo{rows: 27, cols: 132}
		}
		opts := ScreenOpts{NoClear: noClear, NoResponse: true,
			AltScreen: dev, CursorRow: int(len(b) % 30),
			CursorCol: int(len(b) * 7 % 140), MoveCursor: move,
			Codepage: cp}
		if len(b) > 0 {
			opts.NoDataKeys = []AID{AID(0x31 + b[0]%12)}
		}
		data, op, _, err := buildScreen(fieldsFromBytes(b), nil, opts, cp)
		if err != nil {
			return
		}
		server, client := net.Pipe()
		defer func() {
			server.Close()
			client.Close()
		}()
		term := fake5250.New(client, fake5250.Options{
			Codec: cp.(fake5250.Codec)})
		if err := sendRecord(server, 0, op, data); err != nil {
			t.Fatal(err)
		}
		if !term.Wait(2*time.Second, func() bool {
			return term.Records() == 1
		}) {
			t.Fatal("record not processed")
		}
		if n := term.Negatives(); len(n) > 0 {
			t.Fatalf("terminal rejected the stream: %x\n% x", n, data)
		}
		for _, fi := range term.Fields() {
			if fi.FFW1&FFW1Bypass != 0 && (fi.MDT || fi.FFW1&FFW1MDT != 0) {
				t.Fatalf("bypass field with MDT: %+v\n% x", fi, data)
			}
		}
		// A full screen always places the cursor, a NoClear one only
		// with MoveCursor (a fresh fake starts with a locked keyboard, so
		// the unlock moves it in any case).
		if !noClear || move {
			rows, cols := screenDims(dev)
			wr, wc := cursorPos(opts, rows, cols)
			if r, c := term.Cursor(); r != wr || c != wc {
				t.Fatalf("cursor %d,%d, want %d,%d\n% x", r, c, wr, wc,
					data)
			}
		}
	})
}
