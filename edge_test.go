package go5250

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

// After an AID the keyboard is locked, and per the manual only an
// unlocking CC2 releases it. A NoClear screen waiting for a response used
// to send a read without one, which left the operator unable to answer.
func TestNoClearResponseUnlocks(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{{Row: 0, Col: 0, Content: "Status"},
		{Row: 1, Col: 0, Write: true, Name: "a", Length: 5}}
	ch := showAsync(conn, s, nil, ScreenOpts{})
	waitInput(t, term)
	term.PressAID(byte(AIDEnter))
	waitResult(t, ch)

	// What the old code sent: an update plus a read without unlock. The
	// keyboard stays locked, so no key can ever answer it.
	var b Builder
	b.WriteToDisplay(CC1None, CC2None).SBA(0, 0).Attr(0x20).
		ReadMDTFields(CC1None, CC2None)
	SendRecord(conn, OpPutGet, b.Bytes())
	term.Wait(waitTime, func() bool { return term.ReadPending() != 0 })
	if !term.KeyboardLocked() {
		t.Fatal("a read without CC2 unlock should leave the keyboard locked")
	}
	if err := term.PressAID(byte(AIDEnter)); !errors.Is(err,
		fake5250.ErrLocked) {
		t.Fatalf("key accepted: %v", err)
	}

	// The library's NoClear update with a response unlocks in the read.
	ch = showAsync(conn, Screen{{Row: 0, Col: 0, Content: "Again"}}, nil,
		ScreenOpts{NoClear: true})
	waitInput(t, term)
	term.PressAID(byte(AIDPF3))
	if resp := waitResult(t, ch); resp.AID != AIDPF3 ||
		resp.Values["a"] != "" {
		t.Errorf("%+v", resp)
	}
	checkScreen(t, term)
}

// A label longer than the space before the next field stops there instead
// of spilling into the input field, whose value must come back empty.
func TestLongLabelDoesNotFillField(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 2, Col: 0, Content: strings.Repeat("L", 200)},
		{Row: 2, Col: 40, Write: true, Name: "v", Length: 10},
	}
	ch := showAsync(conn, s, nil, ScreenOpts{})
	waitInput(t, term)
	checkScreen(t, term)
	if row := term.Row(2); strings.Count(row, "L") != 39 {
		t.Errorf("row 2 = %q", row)
	}
	term.PressAID(byte(AIDEnter))
	if resp := waitResult(t, ch); resp.Values["v"] != "" {
		t.Errorf("value %q", resp.Values["v"])
	}
}

func TestEndingAttribute(t *testing.T) {
	s := Screen{
		{Row: 0, Col: 0, Content: "Hi", Color: Red},  // ending attribute in col 3
		{Row: 0, Col: 4, Content: "Yo", Color: Blue}, // text fills up to col 7
		{Row: 0, Col: 7, Content: "ok"},              // 0x20: no ending
		{Row: 0, Col: 20, AttributeOnly: true, Color: Pink, Content: "p"},
		{Row: 0, Col: 30, Write: true, Name: "a", Length: 3},
	}
	data, _, _ := mustBuild(t, s, nil, ScreenOpts{NoClear: true,
		NoResponse: true})
	want := []byte{0x04, 0x11, 0x00, 0x08,
		0x11, 0x01, 0x01, 0x28, 0xc8, 0x89, 0x20, // red Hi, end attr
		0x11, 0x01, 0x05, 0x3a, 0xe8, 0x96, // blue Yo, next field follows
		0x11, 0x01, 0x08, 0x20, 0x96, 0x92, // normal ok
		0x11, 0x01, 0x15, 0x38, 0x97, // AttributeOnly runs on
		0x11, 0x01, 0x1f, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x03,
	}
	hexEq(t, data, want)

	// End to end: the cell after the red text is a normal attribute.
	conn, term, _ := startFake(t, fake5250.Options{})
	ShowScreenOpts(s, nil, conn, ScreenOpts{NoResponse: true})
	term.Wait(waitTime, func() bool { return term.Cell(0, 4) == 0x3a })
	if term.Cell(0, 0) != 0x28 || term.Cell(0, 3) != 0x20 ||
		term.Cell(0, 4) != 0x3a {
		t.Errorf("cells % x", []byte{term.Cell(0, 0), term.Cell(0, 3),
			term.Cell(0, 4)})
	}
	checkScreen(t, term)
}

// Both Read Input layouts for signed fields are understood.
func TestReadInputSignedLayouts(t *testing.T) {
	lay := testLayout(t, respScreen) // name 10, qty 6 signed, raw 6, num 4
	head := []byte{0x01, 0x01, 0x00}

	// Manual: the sign cell is not sent (5 bytes for qty).
	manual := append(append([]byte{}, head...), enc("alice     ")...)
	manual = append(manual, enc("   1")...)
	manual = append(manual, 0xd2)
	manual = append(manual, enc("x     0042")...)

	// tn5250/web5250: 6 bytes for qty, the last digit repeated with the
	// sign zone.
	lib := append(append([]byte{}, head...), enc("alice     ")...)
	lib = append(lib, enc("   12")...)
	lib = append(lib, 0xd2)
	lib = append(lib, enc("x     0042")...)

	for name, d := range map[string][]byte{"manual": manual, "lib5250": lib} {
		v := parseFields(d[3:], lay, defaultCodepage)
		if v["name"] != "alice" || v["qty"] != "-12" ||
			v["raw"] != "x     " || v["num"] != "0042" {
			t.Errorf("%s: %q", name, v)
		}
	}
}

// writeRecord sends a record from the client side of a pipe.
func writeRecord(c net.Conn, flags, op byte, data []byte) {
	rec, _ := buildRecord(flags, op, data)
	c.Write(rec)
}

func TestReadScreenAndSaveSkipAIDs(t *testing.T) {
	server, client := pipe(t)
	go func() {
		readRec := func() {
			st := &connState{}
			buf := make([]byte, 1)
			for {
				if _, err := client.Read(buf); err != nil {
					return
				}
				if ev, ok := st.step(buf[0]); ok && ev.kind == evEOR {
					return
				}
			}
		}
		readRec() // Read Screen request
		writeRecord(client, 0, OpNoOp, []byte{1, 1, byte(AIDPrint)})
		writeRecord(client, 0, OpPutGet, []byte{1, 1, byte(AIDEnter)})
		screen := make([]byte, 24*80)
		screen[0] = 0x22
		writeRecord(client, 0, OpNoOp, screen)

		readRec() // Save Screen request
		writeRecord(client, 0, OpPutGet, []byte{1, 1, byte(AIDPF1)})
		writeRecord(client, 0, OpSaveScreen, []byte{ESC, CmdRestoreScreen,
			0x99})
	}()
	buf, err := ReadScreen(server)
	if err != nil || len(buf) != 24*80 || buf[0] != 0x22 {
		t.Fatalf("read screen %v %d", err, len(buf))
	}
	saved, err := SaveScreen(server)
	if err != nil || len(saved) != 3 || saved[2] != 0x99 {
		t.Fatalf("save %v % x", err, saved)
	}
}

// A negative response provoked by a background write surfaces in the
// goroutine that is waiting for input.
func TestBackgroundNegativeResponse(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, Screen{{Row: 0, Col: 0, Write: true, Name: "a",
		Length: 4}}, nil, ScreenOpts{})
	waitInput(t, term)
	var b Builder
	b.WriteToDisplay(CC1None, CC2None).Raw(OrderSBA, 30, 1) // bad row
	if err := SendRecord(conn, OpOutputOnly, b.Bytes()); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		var nr *NegativeResponseError
		if !errors.As(r.err, &nr) || nr.Sense != 0x10050122 ||
			!strings.Contains(nr.Error(), "another goroutine") {
			t.Fatalf("got %v", r.err)
		}
	case <-time.After(waitTime):
		t.Fatal("no error")
	}
}

// A client that never answers DO NEW-ENVIRON still gets a session.
func TestNegotiateIgnoredNewEnviron(t *testing.T) {
	old := environTimeout
	environTimeout = 50 * time.Millisecond
	defer func() { environTimeout = old }()

	server, client := pipe(t)
	res := negotiateAsync(server)
	expect(t, client, []byte{0xff, 0xfd, 0x27, 0xff, 0xfd, 0x18})
	client.Write([]byte{0xff, 0xfb, 0x18}) // TERMINAL-TYPE only
	expect(t, client, []byte{0xff, 0xfa, 0x18, 0x01, 0xff, 0xf0})
	client.Write(append([]byte{0xff, 0xfa, 0x18, 0x00},
		append([]byte("IBM-3179-2"), 0xff, 0xf0)...))
	expect(t, client, []byte{0xff, 0xfd, 0x19, 0xff, 0xfb, 0x19,
		0xff, 0xfd, 0x00, 0xff, 0xfb, 0x00})
	client.Write([]byte{0xff, 0xfb, 0x19, 0xff, 0xfd, 0x19, 0xff, 0xfb,
		0x00, 0xff, 0xfd, 0x00})
	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.dev.SupportsGE() {
		t.Error("SupportsGE on a 5250")
	}
}

func TestNotRealAIDsIgnored(t *testing.T) {
	lay := testLayout(t, respScreen)
	for _, aid := range []byte{0x01, 0x02, 0x03, 0x04, 0x99, 0x40} {
		_, ok, err := parseResponse(Record{Opcode: OpPutGet,
			Data: []byte{1, 1, aid}}, lay, defaultCodepage)
		if ok || err != nil {
			t.Errorf("AID %02x accepted", aid)
		}
	}
}

func TestNegotiateErrorForgets(t *testing.T) {
	server, client := pipe(t)
	fake5250.New(client, fake5250.Options{TermType: "IBM-3812-1",
		Codec: Codepage037().(fake5250.Codec)})
	if _, err := NegotiateTelnet(server); err == nil {
		t.Fatal("printer accepted")
	}
	if hasState(server) {
		t.Fatal("state kept after failed negotiation")
	}
}

func TestRunTransactionsForgets(t *testing.T) {
	conn, _, dev := startFake(t, fake5250.Options{})
	RunTransactions(conn, dev, func(net.Conn, DevInfo, any) (Tx, any,
		error) {
		return nil, nil, nil
	}, nil)
	if hasState(conn) {
		t.Fatal("state kept after RunTransactions")
	}
}

// No state is left behind after 100 sessions that end with the server
// closing the connection while waiting for input.
func TestNoStateLeak(t *testing.T) {
	var conns []net.Conn
	for i := 0; i < 100; i++ {
		server, client := net.Pipe()
		term := fake5250.New(client, fake5250.Options{
			Codec: Codepage037().(fake5250.Codec)})
		if _, err := NegotiateTelnet(server); err != nil {
			t.Fatal(err)
		}
		ch := showAsync(server, Screen{{Row: 0, Col: 0, Write: true,
			Name: "a", Length: 3}}, nil, ScreenOpts{})
		waitInput(t, term)
		server.Close()
		if r := <-ch; r.err == nil {
			t.Fatal("no error after close")
		}
		client.Close()
		conns = append(conns, server)
	}
	leaked := 0
	for _, c := range conns {
		if hasState(c) {
			leaked++
		}
	}
	if leaked != 0 {
		t.Fatalf("%d of 100 connections leaked state", leaked)
	}
}

func TestFitMessage(t *testing.T) {
	long := strings.Repeat("m", 120)
	if got := fitMessage(long, 0, 80, false); len(got) != 78 {
		t.Errorf("col 0: %d", len(got))
	}
	if got := fitMessage(long, 70, 80, false); len(got) != 8 {
		t.Errorf("col 70: %d", len(got))
	}
	if got := fitMessage(long, 0, 80, true); len(got) != 77 {
		t.Errorf("coloured, col 0: %d", len(got))
	}
	if got := fitMessage(long, 0, 132, false); got != long {
		t.Error("wide screen message cut")
	}
	if got := fitMessage("short", -1, 80, false); got != "short" {
		t.Error("unknown error field")
	}
}

func TestEnvNamesAndUnknownTerminalError(t *testing.T) {
	_, _, dev := startFake(t, fake5250.Options{Env: []fake5250.EnvVar{
		{Name: "USER", Value: "U"}, {Name: "KBDTYPE", Value: "USB"},
		{Name: "DEVNAME", Value: "D", UserVar: true}}})
	if got := strings.Join(dev.EnvNames(), ","); got != "DEVNAME,KBDTYPE,USER" {
		t.Errorf("EnvNames %s", got)
	}

	server, client := pipe(t)
	fake5250.New(client, fake5250.Options{TermType: "ibm-3812-1",
		Codec: Codepage037().(fake5250.Codec)})
	_, err := NegotiateTelnet(server)
	var ute *UnknownTerminalError
	if !errors.Is(err, ErrUnknownTerminal) || !errors.As(err, &ute) ||
		ute.Type != "IBM-3812-1" || !strings.Contains(err.Error(),
		"IBM-3812-1") {
		t.Fatalf("got %v", err)
	}
}

// After a read deadline expires, WaitResponse keeps waiting for the same
// screen; a NoClear update in between doesn't disturb it.
func TestWaitResponseAfterDeadline(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 0, Content: "Clock"},
		{Row: 0, Col: 10, Content: "--:--"},
		{Row: 2, Col: 0, Write: true, Name: "a", Length: 8},
	}
	conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	_, err := ShowScreenOpts(s, nil, conn, ScreenOpts{CursorRow: 2,
		CursorCol: 1})
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	conn.SetReadDeadline(time.Time{})
	if _, err := ShowScreenOpts(Screen{{Row: 0, Col: 10, Content: "12:34"}},
		nil, conn, ScreenOpts{NoClear: true, NoResponse: true}); err != nil {
		t.Fatal(err)
	}

	ch := make(chan showResult, 1)
	go func() {
		r, err := WaitResponse(conn, s, ScreenOpts{})
		ch <- showResult{r, err}
	}()
	waitInput(t, term)
	term.Type("later")
	term.PressAID(byte(AIDEnter))
	if resp := waitResult(t, ch); resp.Values["a"] != "later" {
		t.Errorf("%+v", resp)
	}
	rowHas(t, term, 0, "12:34")
}

// Signed content is laid out with the sign in the last cell, so a value
// the terminal returned can be shown again and comes back unchanged.
func TestSignedRoundTrip(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 1, Col: 0, Write: true, Name: "neg", Length: 6, Signed: true},
		{Row: 2, Col: 0, Write: true, Name: "pos", Length: 6, Signed: true},
		{Row: 3, Col: 0, Write: true, Name: "big", Length: 4, Signed: true},
	}
	ch := showAsync(conn, s, map[string]string{"neg": "-42", "pos": "17",
		"big": "-12345"}, ScreenOpts{})
	waitInput(t, term)
	checkScreen(t, term)
	rowHas(t, term, 1, "   42-")
	if term.Cell(2, 6) != 0x40 {
		t.Errorf("sign cell of a positive value: %02x", term.Cell(2, 6))
	}
	term.PressAID(byte(AIDEnter))
	resp := waitResult(t, ch)
	if resp.Values["neg"] != "-42" || resp.Values["pos"] != "17" ||
		resp.Values["big"] != "-345" {
		t.Errorf("%q", resp.Values)
	}
}

// upperOnly is a minimal custom code page: one byte per rune.
type upperOnly struct{}

func (upperOnly) Encode(s string) []byte {
	b := make([]byte, 0, len(s))
	for range s {
		b = append(b, 0xc1)
	}
	return b
}
func (upperOnly) Decode(b []byte) string { return strings.Repeat("A", len(b)) }
func (upperOnly) ID() string             { return "upper" }

func TestCells(t *testing.T) {
	if n := Cells(nil, "hello"); n != 5 {
		t.Errorf("default: %d", n)
	}
	if n := Cells(upperOnly{}, "äöü"); n != 3 {
		t.Errorf("custom: %d", n)
	}
	if cp := Codepage930(); cp != nil {
		if n := Cells(cp, "a日本b"); n != 8 { // a SO xx xx xx xx SI b
			t.Errorf("DBCS: %d", n)
		}
	}
}

// An input field followed directly by PositionOnly text ends one cell
// early, so the terminal's ending attribute stays in front of the text.
func TestFieldBeforePositionOnly(t *testing.T) {
	s := Screen{
		{Row: 1, Col: 0, Write: true, Name: "a", Highlighting: Underscore},
		{Row: 1, Col: 20, PositionOnly: true, Content: "plain"},
	}
	items, err := placeFields(s, nil, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].length != 18 {
		t.Fatalf("length %d, want 18", items[0].length)
	}
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, s, nil, ScreenOpts{})
	waitInput(t, term)
	checkScreen(t, term)
	if term.Cell(1, 19) != 0x20 || !strings.HasPrefix(term.Row(1)[20:],
		"plain") {
		t.Errorf("cell 19 %02x, row %q", term.Cell(1, 19), term.Row(1))
	}
	term.PressAID(byte(AIDEnter))
	waitResult(t, ch)

	// An explicit length that puts the ending attribute under the text.
	s[0].Length = 19
	if _, err := placeFields(s, nil, 24, 80); err == nil ||
		!strings.Contains(err.Error(), "ending attribute") {
		t.Errorf("got %v", err)
	}
	s[0].Length = 18
	if _, err := placeFields(s, nil, 24, 80); err != nil {
		t.Error(err)
	}
}

// A late Read Immediate answer (AID 0x00) is not taken as a key press.
func TestReadResponseSkipsAIDNone(t *testing.T) {
	server, client := pipe(t)
	go func() {
		writeRecord(client, 0, OpPutGet, []byte{1, 1, 0x00, 0xc1, 0xc2})
		writeRecord(client, 0, OpPutGet, []byte{2, 2, byte(AIDPF4)})
	}()
	resp, err := readResponse(server, testLayout(t, respScreen),
		defaultCodepage)
	if err != nil || resp.AID != AIDPF4 || resp.Row != 1 {
		t.Fatalf("%+v %v", resp, err)
	}
}

// ReadImmediate after a timed-out read: on terminals that lock the
// keyboard after answering, the library unlocks it again without moving
// the cursor, so the operator can still answer the queued read.
func TestReadImmediateKeepsQueuedRead(t *testing.T) {
	for _, lock := range []bool{false, true} {
		conn, term, _ := startFake(t, fake5250.Options{
			LockOnReadImmediate: lock})
		s := Screen{
			{Row: 0, Col: 0, Content: "Note:"},
			{Row: 0, Col: 6, Write: true, Name: "a", Length: 10},
			{Row: 1, Col: 6, Write: true, Name: "b", Length: 10},
		}
		conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		if _, err := ShowScreenOpts(s, nil, conn, ScreenOpts{}); !errors.Is(err,
			os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Time{})
		waitInput(t, term)
		term.TypeAt(0, 7, "typed")
		term.SetCursor(1, 9)

		resp, err := ReadImmediate(conn, s, ScreenOpts{})
		if err != nil || resp.Values["a"] != "typed" {
			t.Fatalf("lock %v: %+v %v", lock, resp, err)
		}
		waitInput(t, term)
		if r, c := term.Cursor(); r != 1 || c != 9 {
			t.Errorf("lock %v: cursor moved to %d,%d", lock, r, c)
		}
		checkScreen(t, term)
		ch := make(chan showResult, 1)
		go func() {
			r, err := WaitResponse(conn, s, ScreenOpts{})
			ch <- showResult{r, err}
		}()
		term.PressAID(byte(AIDEnter))
		if r := waitResult(t, ch); r.Values["a"] != "typed" {
			t.Errorf("lock %v: %+v", lock, r)
		}
	}

	// Without a queued read nothing extra is sent.
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{{Row: 0, Col: 0, Write: true, Name: "a", Length: 4}}
	ShowScreenOpts(s, nil, conn, ScreenOpts{NoResponse: true})
	term.Wait(waitTime, func() bool { return term.Records() == 1 })
	if _, err := ReadImmediate(conn, s, ScreenOpts{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := term.Records(); n != 2 {
		t.Errorf("%d records, want 2", n)
	}
}

func TestTerminalFamilies(t *testing.T) {
	cases := []struct {
		tt         string
		ok         bool
		rows, cols int
		color      bool
		dbcs       bool
	}{
		{"IBM-3477-FC", true, 27, 132, true, false},
		{"IBM-3179-2", true, 24, 80, true, false},
		{"IBM-3179-1", true, 24, 80, true, false}, // family default
		{"IBM-5292-1", true, 24, 80, true, false},
		{"IBM-3486-BA", true, 24, 80, false, false},
		{"IBM-3488", true, 24, 80, false, false},
		{"IBM-3197-D1", true, 24, 80, false, false},
		{"IBM-5555-G02", true, 24, 80, false, true},
		{"IBM-3278-2", false, 0, 0, false, false},
		{"IBM-DYNAMIC", false, 0, 0, false, false},
		{"IBM-3812-1", false, 0, 0, false, false},
		{"IBM-5553-B01", false, 0, 0, false, false},
		{"IBM-34860", false, 0, 0, false, false},
		{"XTERM", false, 0, 0, false, false},
	}
	for _, c := range cases {
		m, err := lookupTerminal(c.tt)
		if !c.ok {
			var ute *UnknownTerminalError
			if !errors.As(err, &ute) || ute.Type != c.tt {
				t.Errorf("%s: got %v", c.tt, err)
			}
			continue
		}
		if err != nil || m.rows != c.rows || m.cols != c.cols ||
			m.color != c.color || m.dbcs != c.dbcs {
			t.Errorf("%s: %+v %v", c.tt, m, err)
		}
	}
}

// A coloured error field gets its ending attribute in column 78 at the
// latest, never in column 79.
func TestHandleScreenColouredErrorField(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	name := "a_field_with_a_really_long_name_that_makes_the_message_overflow"
	s := Screen{
		{Row: 2, Col: 0, Write: true, Name: name, Length: 10},
		{Row: 23, Col: 0, Name: "err", Color: Red},
	}
	done := make(chan error, 1)
	go func() {
		_, err := HandleScreen(s, Rules{name: {Validator: NonBlank}}, nil,
			[]AID{AIDEnter}, []AID{AIDPF3}, "err", 2, 1, conn)
		done <- err
	}()
	waitInput(t, term)
	term.PressAID(byte(AIDEnter))
	waitInput(t, term)
	rowHas(t, term, 23, "Value for a_field")
	if term.Cell(23, 78) != 0x20 || term.Cell(23, 79) != 0x00 {
		t.Errorf("cols 78/79: %02x %02x", term.Cell(23, 78),
			term.Cell(23, 79))
	}
	checkScreen(t, term)
	term.PressAID(byte(AIDPF3))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
