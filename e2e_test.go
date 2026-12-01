package go5250

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

const waitTime = 2 * time.Second

type showResult struct {
	resp Response
	err  error
}

func showAsync(conn net.Conn, s Screen, values map[string]string,
	opts ScreenOpts) chan showResult {

	ch := make(chan showResult, 1)
	go func() {
		r, err := ShowScreenOpts(s, values, conn, opts)
		ch <- showResult{r, err}
	}()
	return ch
}

// waitInput waits until the terminal accepts keys.
func waitInput(t *testing.T, term *fake5250.Terminal) {
	t.Helper()
	if !term.Wait(waitTime, func() bool {
		return term.ReadPending() != 0 && !term.KeyboardLocked()
	}) {
		t.Fatalf("terminal never became ready (read %02x, locked %v, "+
			"negatives %x)", term.ReadPending(), term.KeyboardLocked(),
			term.Negatives())
	}
}

func waitResult(t *testing.T, ch chan showResult) Response {
	t.Helper()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.resp
	case <-time.After(waitTime):
		t.Fatal("no response")
	}
	return Response{}
}

// checkScreen verifies the terminal accepted everything and that nothing
// was written into the last column of an 80 column screen.
func checkScreen(t *testing.T, term *fake5250.Terminal) {
	t.Helper()
	if n := term.Negatives(); len(n) > 0 {
		t.Fatalf("negative responses: %x", n)
	}
	rows, cols := term.Size()
	if cols != 80 {
		return
	}
	for r := 0; r < rows; r++ {
		if c := term.Cell(r, 79); c >= 0x40 && c != 0x40 {
			t.Errorf("row %d: text in column 79: %q", r, term.Row(r))
		}
	}
}

func rowHas(t *testing.T, term *fake5250.Terminal, row int, text string) {
	t.Helper()
	if !strings.Contains(term.Row(row), text) {
		t.Errorf("row %d = %q, want it to contain %q", row, term.Row(row),
			text)
	}
}

func TestShowScreenRoundTrip(t *testing.T) {
	conn, term, dev := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 30, Intense: true, Content: "Sign On"},
		{Row: 2, Col: 0, Content: "User . . ."},
		{Row: 2, Col: 11, Write: true, Name: "user", Length: 10,
			Highlighting: Underscore},
		{Row: 2, Col: 22, Content: "<-"},
		{Row: 3, Col: 0, Content: "Program  ."},
		{Row: 3, Col: 11, Write: true, Name: "prog", Length: 10,
			Content: "MAIN"},
		{Row: 3, Col: 22, Content: "<-"},
	}
	ch := showAsync(conn, s, map[string]string{"user": "QSECOFR"},
		ScreenOpts{CursorRow: 2, CursorCol: 12, Codepage: dev.Codepage()})
	waitInput(t, term)
	checkScreen(t, term)

	rowHas(t, term, 0, "Sign On")
	rowHas(t, term, 2, "User . . . QSECOFR    <-")
	rowHas(t, term, 3, "Program  . MAIN       <-")
	if r, c := term.Cursor(); r != 2 || c != 12 {
		t.Errorf("cursor %d,%d", r, c)
	}
	fields := term.Fields()
	if len(fields) != 2 {
		t.Fatalf("fields %+v", fields)
	}
	for _, f := range fields {
		// SOH came before the SFs, so the MDT bits survived.
		if !f.MDT || f.Length != 10 {
			t.Errorf("field %+v", f)
		}
	}
	if fields[0].Attr != 0x24 {
		t.Errorf("underscore attribute %02x", fields[0].Attr)
	}
	// The ending attribute the terminal wrote after "user" was
	// overwritten by the "<-" field's own attribute.
	if term.Cell(2, 22) != 0x20 || !strings.HasPrefix(term.Row(2)[23:],
		"<-") {
		t.Errorf("row 2 after field: %q", term.Row(2))
	}
	if h := term.Header(); len(h) != 7 || h[3] != 24 {
		t.Errorf("SOH header % x", h)
	}

	term.SetCursor(2, 12)
	if err := term.EraseEOF(); err != nil {
		t.Fatal(err)
	}
	if err := term.Type("BOB"); err != nil {
		t.Fatal(err)
	}
	if err := term.PressAID(byte(AIDEnter)); err != nil {
		t.Fatal(err)
	}
	resp := waitResult(t, ch)
	if resp.AID != AIDEnter || resp.Row != 2 || resp.Col != 15 {
		t.Errorf("aid/cursor %+v", resp)
	}
	if resp.Values["user"] != "BOB" || resp.Values["prog"] != "MAIN" {
		t.Errorf("values %q", resp.Values)
	}
	if !term.KeyboardLocked() || term.ReadPending() != 0 {
		t.Error("keyboard should be locked after the AID")
	}
	if err := term.PressAID(byte(AIDEnter)); !errors.Is(err,
		fake5250.ErrLocked) {
		t.Errorf("second key: %v", err)
	}
}

func TestWideScreen(t *testing.T) {
	conn, term, dev := startFake(t, fake5250.Options{TermType: "IBM-3477-FC"})
	s := Screen{
		{Row: 0, Col: 100, Content: "wide"},
		{Row: 26, Col: 120, Write: true, Name: "f"},
	}
	ch := showAsync(conn, s, nil, ScreenOpts{AltScreen: dev,
		CursorRow: 26, CursorCol: 121})
	waitInput(t, term)
	checkScreen(t, term)
	if r, c := term.Size(); r != 27 || c != 132 {
		t.Fatalf("size %dx%d", r, c)
	}
	rowHas(t, term, 0, "wide")
	if f := term.Fields(); len(f) != 1 || f[0].Length != 10 {
		t.Fatalf("fields %+v", f)
	}
	term.Type("hi")
	term.PressAID(byte(AIDPF12))
	resp := waitResult(t, ch)
	if resp.AID != AIDPF12 || resp.Values["f"] != "hi" {
		t.Errorf("%+v", resp)
	}

	// Without AltScreen the same terminal gets a 24x80 screen.
	ch = showAsync(conn, Screen{{Row: 0, Col: 0, Content: "narrow"}}, nil,
		ScreenOpts{NoResponse: true})
	waitResult(t, ch)
	term.Wait(waitTime, func() bool { r, _ := term.Size(); return r == 24 })
	if r, c := term.Size(); r != 24 || c != 80 {
		t.Fatalf("size %dx%d", r, c)
	}
}

func TestSignedAndSpecialKeys(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 1, Col: 0, Content: "Amount"},
		{Row: 1, Col: 10, Write: true, Name: "amt", Length: 6,
			Signed: true},
	}
	ch := showAsync(conn, s, nil, ScreenOpts{CursorRow: 1, CursorCol: 11})
	waitInput(t, term)
	checkScreen(t, term)
	if err := term.Type("-42"); err != nil {
		t.Fatal(err)
	}
	term.PressAID(byte(AIDEnter))
	if resp := waitResult(t, ch); resp.Values["amt"] != "-42" {
		t.Errorf("signed value %q", resp.Values["amt"])
	}

	for _, key := range []struct {
		press func() error
		aid   AID
	}{
		{func() error { return term.PressAID(byte(AIDClear)) }, AIDClear},
		{func() error { return term.PressAID(byte(AIDPrint)) }, AIDPrint},
		{func() error { term.SysReq(); return nil }, AIDSysReq},
		{func() error { term.Attn(); return nil }, AIDAttn},
	} {
		ch := showAsync(conn, s, nil, ScreenOpts{})
		waitInput(t, term)
		if err := key.press(); err != nil {
			t.Fatal(err)
		}
		resp := waitResult(t, ch)
		if resp.AID != key.aid || resp.Values != nil {
			t.Errorf("%s: %+v", AIDtoString(key.aid), resp)
		}
	}
}

// Example3 from go3270: one goroutine waits in ShowScreenOpts while
// another keeps a clock field up to date with NoClear/NoResponse. Typed but
// unsent input, the cursor and the pending read must all survive.
func TestLiveUpdateWhileReading(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 35, Intense: true, Content: "5250 Clock"},
		{Row: 5, Col: 5, Color: Turquoise, Content: "The time is:"},
		{Row: 5, Col: 30, Color: Yellow, Content: "XX:XX:XX"},
		{Row: 7, Col: 5, Content: "Note:"},
		{Row: 7, Col: 11, Write: true, Name: "note", Length: 20},
		{Row: 22, Col: 0, Content: "PF3 Exit"},
	}
	refresh := Screen{s[2]}

	ch := showAsync(conn, s, nil, ScreenOpts{CursorRow: 7, CursorCol: 12})
	waitInput(t, term)
	if err := term.TypeAt(7, 12, "hello"); err != nil {
		t.Fatal(err)
	}
	r0, c0 := term.Cursor()

	for i := 1; i <= 3; i++ {
		before := term.Records()
		refresh[0].Content = fmt.Sprintf("10:00:0%d", i)
		_, err := ShowScreenOpts(refresh, nil, conn,
			ScreenOpts{NoClear: true, NoResponse: true})
		if err != nil {
			t.Fatal(err)
		}
		term.Wait(waitTime, func() bool { return term.Records() > before })
		if term.ReadPending() == 0 || term.KeyboardLocked() {
			t.Fatalf("refresh %d disturbed the read/keyboard", i)
		}
		if r, c := term.Cursor(); r != r0 || c != c0 {
			t.Fatalf("refresh %d moved the cursor to %d,%d", i, r, c)
		}
	}
	select {
	case r := <-ch:
		t.Fatalf("reader returned early: %+v", r)
	default:
	}
	checkScreen(t, term)
	rowHas(t, term, 5, "10:00:03")
	rowHas(t, term, 7, "hello")

	term.PressAID(byte(AIDEnter))
	resp := waitResult(t, ch)
	if resp.Values["note"] != "hello" {
		t.Errorf("note = %q", resp.Values["note"])
	}
}

func TestNoClearRedefinesFields(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 1, Col: 0, Content: "A"},
		{Row: 1, Col: 2, Write: true, Name: "a", Length: 5},
		{Row: 2, Col: 2, Write: true, Name: "b", Length: 5},
	}
	_, err := ShowScreenOpts(s, nil, conn, ScreenOpts{NoResponse: true})
	if err != nil {
		t.Fatal(err)
	}
	// Redraw the same fields without clearing; wait for an answer.
	ch := showAsync(conn, s, map[string]string{"a": "new"},
		ScreenOpts{NoClear: true})
	waitInput(t, term)
	checkScreen(t, term)
	if f := term.Fields(); len(f) != 2 {
		t.Fatalf("fields %+v", f)
	}
	term.PressAID(byte(AIDEnter))
	if resp := waitResult(t, ch); resp.Values["a"] != "new" {
		t.Errorf("%+v", resp)
	}
}

func TestHandleScreenValidation(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 0, Content: "Order entry"},
		{Row: 2, Col: 0, Content: "User"},
		{Row: 2, Col: 10, Write: true, Name: "user", Length: 10},
		{Row: 3, Col: 0, Content: "Code"},
		{Row: 3, Col: 10, Write: true, Name: "code", Length: 10},
		{Row: 4, Col: 0, Content: "Keep"},
		{Row: 4, Col: 10, Write: true, Name: "keep", Length: 10,
			Content: "k1"},
		{Row: 21, Col: 0, Name: "err", Color: Red},
		{Row: 22, Col: 0, Content: "Enter=Accept PF3=Exit"},
	}
	rules := Rules{
		"user": {Validator: NonBlank},
		"code": {MustChange: true, ErrorText: "Change the code"},
		"keep": {Reset: true},
	}
	type result struct {
		resp Response
		err  error
	}
	done := make(chan result, 1)
	go func() {
		// Reset fields show their Content, as in go3270, even with an
		// override in values.
		r, err := HandleScreen(s, rules, map[string]string{"code": "abc",
			"keep": "v1"},
			[]AID{AIDEnter}, []AID{AIDPF3}, "err", 2, 11, conn)
		done <- result{r, err}
	}()

	// Unknown key.
	waitInput(t, term)
	rowHas(t, term, 3, "abc")
	rowHas(t, term, 4, "k1")
	term.PressAID(byte(AIDPF5))
	waitInput(t, term)
	rowHas(t, term, 21, "PF5: unknown key")

	// Empty user: validator without ErrorText.
	term.TypeAt(4, 11, "zz")
	term.PressAID(byte(AIDEnter))
	waitInput(t, term)
	rowHas(t, term, 21, "Value for user is not valid")
	rowHas(t, term, 4, "k1") // reset despite the typed value

	// User given, code still the initial value from the values map.
	term.TypeAt(2, 11, "bob")
	term.PressAID(byte(AIDEnter))
	waitInput(t, term)
	rowHas(t, term, 21, "Change the code")
	rowHas(t, term, 2, "bob") // operator input kept
	checkScreen(t, term)

	term.SetCursor(3, 11)
	term.EraseEOF()
	term.Type("xyz")
	term.PressAID(byte(AIDEnter))
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.resp.Values["user"] != "bob" || r.resp.Values["code"] != "xyz" {
		t.Errorf("%q", r.resp.Values)
	}

	// Exit keys return without validation.
	go func() {
		r, err := HandleScreen(s, rules, nil, []AID{AIDEnter},
			[]AID{AIDPF3}, "err", 2, 11, conn)
		done <- result{r, err}
	}()
	waitInput(t, term)
	term.PressAID(byte(AIDPF3))
	if r := <-done; r.err != nil || r.resp.AID != AIDPF3 {
		t.Errorf("%+v", r)
	}
}

func TestRunTransactions(t *testing.T) {
	conn, term, dev := startFake(t, fake5250.Options{})
	var greet Tx
	ask := func(conn net.Conn, dev DevInfo, data any) (Tx, any, error) {
		if data.(string) != "start" {
			return nil, nil, fmt.Errorf("bad data %v", data)
		}
		resp, err := HandleScreen(Screen{
			{Row: 0, Col: 0, Content: "Your name:"},
			{Row: 0, Col: 11, Write: true, Name: "name", Length: 20},
			{Row: 23, Col: 0, Name: "err"},
		}, Rules{"name": {Validator: NonBlank}}, nil, []AID{AIDEnter},
			nil, "err", 0, 12, conn, dev.Codepage())
		if err != nil {
			return nil, nil, err
		}
		return greet, resp.Values["name"], nil
	}
	greet = func(conn net.Conn, dev DevInfo, data any) (Tx, any, error) {
		_, err := ShowScreenOpts(Screen{
			{Row: 5, Col: 5, Content: "Hello, " + data.(string)},
		}, nil, conn, ScreenOpts{Codepage: dev.Codepage()})
		return nil, nil, err
	}

	done := make(chan error, 1)
	go func() { done <- RunTransactions(conn, dev, ask, "start") }()
	waitInput(t, term)
	term.Type("Ann")
	term.PressAID(byte(AIDEnter))
	waitInput(t, term)
	rowHas(t, term, 5, "Hello, Ann")
	checkScreen(t, term)
	term.PressAID(byte(AIDEnter))
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// A nil DevInfo gets the 24x80 default.
	var got DevInfo
	RunTransactions(conn, nil, func(c net.Conn, d DevInfo,
		_ any) (Tx, any, error) {
		got = d
		return nil, nil, nil
	}, nil)
	if r, c := got.AltDimensions(); r != 24 || c != 80 {
		t.Errorf("default dev %dx%d", r, c)
	}
}

func TestRawFunctions(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 0, Content: "Raw"},
		{Row: 1, Col: 0, Write: true, Name: "a", Length: 8},
		{Row: 2, Col: 0, Write: true, Name: "b", Length: 4, Content: "bb"},
	}
	if _, err := ShowScreenOpts(s, nil, conn, ScreenOpts{CursorRow: 1,
		CursorCol: 1, NoResponse: true}); err != nil {
		t.Fatal(err)
	}
	term.Wait(waitTime, func() bool { return !term.KeyboardLocked() })
	term.TypeAt(1, 1, "typed")

	resp, err := ReadImmediate(conn, s, ScreenOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.AID != AIDNone || resp.Values["a"] != "typed" ||
		resp.Values["b"] != "bb" {
		t.Errorf("read immediate %+v", resp)
	}

	buf, err := ReadScreen(conn)
	if err != nil || len(buf) != 24*80 || buf[0] != 0x20 ||
		Codepage037().Decode(buf[1:4]) != "Raw" {
		t.Fatalf("read screen %v % x", err, buf[:8])
	}

	saved, err := SaveScreen(conn)
	if err != nil || len(saved) < 2 || saved[0] != ESC ||
		saved[1] != CmdRestoreScreen {
		t.Fatalf("save %v % x", err, saved)
	}
	ShowScreenOpts(Screen{{Row: 0, Col: 0, Content: "Other"}}, nil, conn,
		ScreenOpts{NoResponse: true})
	term.Wait(waitTime, func() bool {
		return strings.Contains(term.Row(0), "Other")
	})
	if err := RestoreScreen(conn, saved); err != nil {
		t.Fatal(err)
	}
	if !term.Wait(waitTime, func() bool {
		return strings.Contains(term.Row(1), "typed")
	}) {
		t.Fatalf("restore: %q", term.Row(1))
	}

	if err := WriteErrorLine(conn, strings.Repeat("E", 100), nil); err != nil {
		t.Fatal(err)
	}
	term.Wait(waitTime, func() bool { _, e := term.ErrorLine(); return e })
	line, inErr := term.ErrorLine()
	if !inErr || len(line) != 79 || line[0] != 0x22 || line[78] != 0x20 {
		t.Errorf("error line %v % x", inErr, line)
	}

	SetMessageLight(conn, true)
	SoundAlarm(conn)
	if !term.Wait(waitTime, func() bool {
		return term.MessageLight() && term.Alarms() == 1
	}) {
		t.Error("message light / alarm")
	}
	checkScreen(t, term)
}

func TestHelpInErrorState(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	ch := showAsync(conn, Screen{{Row: 0, Col: 0, Write: true, Name: "a",
		Length: 4}}, nil, ScreenOpts{})
	waitInput(t, term)
	term.OperatorError(5)
	term.Help()
	resp := waitResult(t, ch)
	if resp.AID != AIDHelpError || resp.ErrorCode != 5 {
		t.Errorf("%+v", resp)
	}
}

func TestNegativeResponseSurfaces(t *testing.T) {
	conn, _, _ := startFake(t, fake5250.Options{})
	var b Builder
	b.ClearUnit().WriteToDisplay(CC1None, CC2Unlock).Raw(OrderSBA, 0, 1).
		ReadMDTFields(CC1None, CC2None)
	if err := SendRecord(conn, OpPutGet, b.Bytes()); err != nil {
		t.Fatal(err)
	}
	_, err := readResponse(conn, nil, defaultCodepage)
	var nr *NegativeResponseError
	if !errors.As(err, &nr) || nr.Sense != 0x10050122 {
		t.Fatalf("got %v", err)
	}
}

func TestPostSendCallback(t *testing.T) {
	conn, _, _ := startFake(t, fake5250.Options{})
	var got int
	boom := errors.New("boom")
	_, err := ShowScreenOpts(Screen{{Row: 0, Col: 0, Content: "x"}}, nil,
		conn, ScreenOpts{CallbackData: 42, PostSendCallback: func(d any) error {
			got, _ = d.(int)
			return boom
		}})
	if !errors.Is(err, boom) || got != 42 {
		t.Fatalf("%v %v", err, got)
	}
}
