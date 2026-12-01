package go5250

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestBuildRecordGolden(t *testing.T) {
	got, err := buildRecord(0, OpMessageOn, nil)
	if err != nil {
		t.Fatal(err)
	}
	// RFC 1205 example: message light on.
	want := []byte{0x00, 0x0a, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x00, 0x00,
		0x0b, 0xff, 0xef}
	if !bytes.Equal(got, want) {
		t.Fatalf("got % x\nwant % x", got, want)
	}

	// Read MDT invite, also from RFC 1205.
	got, _ = buildRecord(0, OpInvite, []byte{0x04, 0x52, 0x00, 0x00})
	want = []byte{0x00, 0x0e, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x00, 0x00,
		0x01, 0x04, 0x52, 0x00, 0x00, 0xff, 0xef}
	if !bytes.Equal(got, want) {
		t.Fatalf("got % x\nwant % x", got, want)
	}
}

func TestBuildRecordDoublesIAC(t *testing.T) {
	got, _ := buildRecord(0, OpPutGet, []byte{0x01, 0xff, 0x02})
	// Length counts the undoubled bytes: 10 + 3.
	want := []byte{0x00, 0x0d, 0x12, 0xa0, 0x00, 0x00, 0x04, 0x00, 0x00,
		0x03, 0x01, 0xff, 0xff, 0x02, 0xff, 0xef}
	if !bytes.Equal(got, want) {
		t.Fatalf("got % x\nwant % x", got, want)
	}
	if _, err := buildRecord(0, 0, make([]byte, maxRecordLen)); err == nil {
		t.Fatal("oversized record accepted")
	}
}

func TestParseRecord(t *testing.T) {
	rec, err := parseRecord([]byte{0x00, 0x0e, 0x12, 0xa0, 0x00, 0x00, 0x04,
		0x80, 0x00, 0x00, 0x10, 0x05, 0x01, 0x22})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Flags != FlagERR || rec.Opcode != 0 ||
		!bytes.Equal(rec.Data, []byte{0x10, 0x05, 0x01, 0x22}) {
		t.Fatalf("bad parse %+v", rec)
	}
	for _, bad := range [][]byte{
		{0x00, 0x05, 0x12},
		{0x00, 0x0a, 0x12, 0xa1, 0, 0, 4, 0, 0, 3},
		{0x00, 0x0a, 0x12, 0xa0, 0, 0, 9, 0, 0, 3},
	} {
		if _, err := parseRecord(bad); !errors.Is(err, ErrTelnetError) {
			t.Errorf("% x: got %v", bad, err)
		}
	}
}

// pipe returns both ends of a net.Pipe and cleans up the library state.
func pipe(t *testing.T) (server, client net.Conn) {
	t.Helper()
	server, client = net.Pipe()
	t.Cleanup(func() {
		server.Close()
		client.Close()
		Forget(server)
	})
	return server, client
}

// A record split across reads, with a read deadline expiring in between
// (and even in the middle of the IAC EOR), must come out whole.
func TestReadRecordSplitAcrossDeadline(t *testing.T) {
	server, client := pipe(t)
	rec, _ := buildRecord(0, OpPutGet, []byte{0x05, 0x0a, 0xf1, 0x11, 0x05,
		0x0b, 0xff, 0xc1})
	parts := [][]byte{rec[:4], rec[4:13], rec[13 : len(rec)-1],
		rec[len(rec)-1:]}

	for i, p := range parts {
		// net.Pipe writes block until read, so write in the background
		// and let ReadRecord consume the bytes before its deadline hits.
		done := make(chan struct{})
		go func() {
			client.Write(p)
			close(done)
		}()
		server.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		got, err := ReadRecord(server)
		<-done
		if i < len(parts)-1 {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("part %d: expected timeout, got %v %+v", i, err,
					got)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got.Opcode != OpPutGet || !bytes.Equal(got.Data,
			[]byte{0x05, 0x0a, 0xf1, 0x11, 0x05, 0x0b, 0xff, 0xc1}) {
			t.Fatalf("got %+v", got)
		}
	}
}

func TestReadRecordFiltersTelnet(t *testing.T) {
	server, client := pipe(t)
	rec, _ := buildRecord(0, OpPutGet, []byte{0x01, 0x01, 0xf1})
	stream := []byte{tnIAC, tnDO, 0x06, tnIAC, tnNOP} // DO TIMING-MARK, NOP
	stream = append(stream, rec[:5]...)
	stream = append(stream, tnIAC, tnSB, 0x27, 0x02, 0x00, 'X', tnIAC, tnSE)
	stream = append(stream, rec[5:]...)
	stream = append(stream, tnIAC, tnEOR) // empty record, ignored
	stream = append(stream, rec...)
	go client.Write(stream)
	for i := 0; i < 2; i++ {
		got, err := ReadRecord(server)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Data, []byte{0x01, 0x01, 0xf1}) {
			t.Fatalf("record %d: % x", i, got.Data)
		}
	}
}

func TestReadRecordForgetsClosedConn(t *testing.T) {
	server, client := pipe(t)
	stateFor(server)
	client.Close()
	if _, err := ReadRecord(server); err == nil {
		t.Fatal("expected error")
	}
	if _, ok := connStates.Load(server); ok {
		t.Fatal("state kept for a closed connection")
	}
}

// A record longer than the 16 bit length field allows is discarded up to
// its EOR and reported; the record after it is read normally.
func TestReadRecordTooLong(t *testing.T) {
	server, client := pipe(t)
	go func() {
		big := make([]byte, maxRecordLen+100)
		for i := range big {
			big[i] = 0x40
		}
		client.Write(append(big, tnIAC, tnEOR))
		rec, _ := buildRecord(0, OpPutGet, []byte{1, 1, 0xf1})
		client.Write(rec)
	}()
	if _, err := ReadRecord(server); !errors.Is(err, ErrTelnetError) {
		t.Fatalf("got %v", err)
	}
	st := stateFor(server)
	if cap(st.rec) > 2*maxRecordLen {
		t.Errorf("record buffer grew to %d", cap(st.rec))
	}
	got, err := ReadRecord(server)
	if err != nil || got.Opcode != OpPutGet {
		t.Fatalf("next record: %+v %v", got, err)
	}
}

// Subnegotiations are capped; an oversized one is dropped whole.
func TestSubnegotiationCap(t *testing.T) {
	st := &connState{}
	feed := func(b []byte) (evs []tnEvent) {
		for _, c := range b {
			if ev, ok := st.step(c); ok {
				evs = append(evs, ev)
			}
		}
		return evs
	}
	big := []byte{tnIAC, tnSB, 0x27, 0x00}
	for i := 0; i < 10*maxSBLen; i++ {
		big = append(big, 'x')
	}
	big = append(big, tnIAC, tnSE)
	if evs := feed(big); len(evs) != 0 {
		t.Fatalf("oversized subnegotiation produced %d events", len(evs))
	}
	if len(st.sb) > maxSBLen {
		t.Fatalf("sb buffer %d bytes", len(st.sb))
	}
	evs := feed([]byte{tnIAC, tnSB, 0x18, 0x00, 'A', tnIAC, tnSE, 0x41})
	if len(evs) != 2 || evs[0].kind != evSB || string(evs[0].sb) !=
		"\x18\x00A" || evs[1].kind != evData {
		t.Fatalf("after overflow: %+v", evs)
	}
}

// failConn fails every read and write with a non-timeout error.
type failConn struct{ net.Conn }

var errBroken = errors.New("broken")

func (failConn) Read([]byte) (int, error)  { return 0, errBroken }
func (failConn) Write([]byte) (int, error) { return 0, errBroken }

func hasState(c net.Conn) bool {
	_, ok := connStates.Load(c)
	return ok
}

func TestStateDroppedOnErrors(t *testing.T) {
	server, _ := pipe(t)
	fc := failConn{server}

	stateFor(fc)
	if _, err := ReadRecord(fc); !errors.Is(err, errBroken) || hasState(fc) {
		t.Errorf("read error: %v, state kept %v", err, hasState(fc))
	}
	stateFor(fc)
	if err := SendRecord(fc, OpNoOp, nil); !errors.Is(err, errBroken) ||
		hasState(fc) {
		t.Errorf("write error: %v, state kept %v", err, hasState(fc))
	}

	// Writing never creates state.
	server2, client2 := pipe(t)
	go io.Copy(io.Discard, client2)
	if err := SendRecord(server2, OpNoOp, nil); err != nil {
		t.Fatal(err)
	}
	if hasState(server2) {
		t.Error("SendRecord created state")
	}

	// A timeout keeps it.
	stateFor(server2)
	server2.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
	if _, err := ReadRecord(server2); !errors.Is(err,
		os.ErrDeadlineExceeded) || !hasState(server2) {
		t.Errorf("timeout: %v, state kept %v", err, hasState(server2))
	}
}
