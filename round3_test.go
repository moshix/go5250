package go5250

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/moshix/go5250/internal/fake5250"
)

func TestPFKeyMask(t *testing.T) {
	m, err := pfKeyMask([]AID{AIDPF1, AIDPF24, AIDPF3, AIDPF12, AIDPF13})
	if err != nil || m != 1|1<<23|1<<2|1<<11|1<<12 {
		t.Fatalf("%06x %v", m, err)
	}
	for _, bad := range []AID{AIDEnter, AIDClear, AIDRollUp, AIDNone,
		AIDSysReq} {
		if _, err := pfKeyMask([]AID{bad}); err == nil {
			t.Errorf("%s accepted", AIDtoString(bad))
		}
	}

	// F3 and F12: byte 6 (F16..F9) 0x08, byte 7 (F8..F1) 0x04.
	data, _, _ := mustBuild(t, Screen{{Row: 0, Col: 0, Content: "x"}}, nil,
		ScreenOpts{NoDataKeys: []AID{AIDPF3, AIDPF12}})
	if !bytes.Contains(data, []byte{0x01, 0x07, 0x00, 0x00, 0x00, 0x18,
		0x00, 0x08, 0x04}) {
		t.Errorf("SOH mask missing: % x", data)
	}
	if _, _, _, err := buildScreen(Screen{}, nil,
		ScreenOpts{NoDataKeys: []AID{AIDEnter}}, defaultCodepage); err == nil {
		t.Error("Enter accepted as a no-data key")
	}
}

var mandatoryScreen = Screen{
	{Row: 0, Col: 0, Content: "Name"},
	{Row: 0, Col: 10, Write: true, Name: "name", Length: 10,
		Mandatory: true},
	{Row: 1, Col: 0, Content: "Code"},
	{Row: 1, Col: 10, Write: true, Name: "code", Length: 4,
		MandatoryFill: true},
	{Row: 22, Col: 0, Content: "F3=Exit"},
}

// An unentered mandatory enter field blocks Enter and function keys
// (error 0007) whether or not the key is in the PF mask: per GA21-9247 the
// mask only suppresses the data. Once the field is keyed into, a masked
// F3 returns without data.
func TestMandatoryFieldAndF3(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{CheckFields: true})
	ch := showAsync(conn, mandatoryScreen, nil, ScreenOpts{})
	waitInput(t, term)
	if err := term.PressAID(byte(AIDPF3)); !errors.Is(err,
		fake5250.ErrOperator) || term.ErrorCode() != 7 {
		t.Fatalf("F3: %v, code %d", err, term.ErrorCode())
	}
	term.Reset()
	// Enter is checked as well.
	if err := term.PressAID(byte(AIDEnter)); !errors.Is(err,
		fake5250.ErrOperator) {
		t.Fatalf("Enter: %v", err)
	}
	term.Reset()
	// A partly filled mandatory fill field may not be left (0014).
	term.TypeAt(0, 11, "bob")
	term.TypeAt(1, 11, "12")
	if err := term.PressAID(byte(AIDEnter)); !errors.Is(err,
		fake5250.ErrOperator) || term.ErrorCode() != 14 {
		t.Fatalf("mandatory fill: %v, code %d", err, term.ErrorCode())
	}
	term.Reset()
	term.TypeAt(1, 13, "34")
	if err := term.PressAID(byte(AIDEnter)); err != nil {
		t.Fatal(err)
	}
	if r := waitResult(t, ch); r.Values["name"] != "bob" ||
		r.Values["code"] != "1234" {
		t.Errorf("%+v", r)
	}

	ch = showAsync(conn, mandatoryScreen, nil,
		ScreenOpts{NoDataKeys: []AID{AIDPF3}})
	waitInput(t, term)
	checkScreen(t, term)
	if err := term.PressAID(byte(AIDPF3)); !errors.Is(err,
		fake5250.ErrOperator) || term.ErrorCode() != 7 {
		t.Fatalf("masked F3 with empty mandatory field: %v, code %d", err,
			term.ErrorCode())
	}
	term.Reset()
	// An empty MandatoryFill field the operator never started doesn't
	// block anything; only an active, partly keyed one does.
	term.TypeAt(0, 11, "x")
	if err := term.PressAID(byte(AIDPF3)); err != nil {
		t.Fatalf("masked F3: %v", err)
	}
	r := waitResult(t, ch)
	if r.AID != AIDPF3 || len(r.Values) != 0 {
		t.Errorf("%+v", r)
	}
}

// A pfkey that is also a no-data key returns at once in HandleScreenOpts:
// the rules don't run against values the terminal didn't send.
func TestHandleScreenOptsNoDataPFKey(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{})
	s := Screen{
		{Row: 0, Col: 0, Write: true, Name: "a", Length: 8, Content: "init"},
		{Row: 21, Col: 0, Name: "err"},
	}
	done := make(chan error, 1)
	var resp Response
	go func() {
		var err error
		// With the initial value in values, validating F5's (absent) data
		// would see the unchanged "init" and fail MustChange forever.
		resp, err = HandleScreenOpts(s, Rules{"a": {MustChange: true}},
			map[string]string{"a": "init"}, []AID{AIDEnter, AIDPF5}, nil,
			"err", conn,
			ScreenOpts{NoDataKeys: []AID{AIDPF5}})
		done <- err
	}()
	waitInput(t, term)
	term.PressAID(byte(AIDPF5))
	select {
	case err := <-done:
		if err != nil || resp.AID != AIDPF5 || len(resp.Values) != 0 {
			t.Fatalf("%+v %v", resp, err)
		}
	case <-time.After(waitTime):
		t.Fatalf("F5 did not return; row 21 %q", term.Row(21))
	}
}

// mixedCustom is a custom DBCS page without EncodeCells: it maps 'a' to
// 0x81 and 'K' to the double-byte pair 0x45 0x62 inside SO/SI.
type mixedCustom struct{}

func (mixedCustom) Encode(s string) []byte {
	var b []byte
	for _, r := range s {
		if r == 'K' {
			b = append(b, 0x0e, 0x45, 0x62, 0x0f)
		} else {
			b = append(b, 0x81)
		}
	}
	return b
}
func (mixedCustom) Decode(b []byte) string { return "" }
func (mixedCustom) ID() string             { return "mixed" }
func (mixedCustom) DBCS() bool             { return true }

func TestCustomDBCSKeepsShifts(t *testing.T) {
	cp := mixedCustom{}
	if b, n := encodeCells(cp, "aK", 10); !bytes.Equal(b,
		[]byte{0x81, 0x0e, 0x45, 0x62, 0x0f}) || n != 5 {
		t.Errorf("full: % x", b)
	}
	// Four cells: 'a', then SO + pair + SI needs four more: dropped.
	if b, _ := encodeCells(cp, "aK", 4); !bytes.Equal(b, []byte{0x81}) {
		t.Errorf("cut before the run: % x", b)
	}
	// Two pairs in one run, budget for one: closed with SI.
	enc := []byte{0x0e, 0x45, 0x62, 0x45, 0x66, 0x0f}
	if b := truncateMixed(enc, 5); !bytes.Equal(b,
		[]byte{0x0e, 0x45, 0x62, 0x0f}) {
		t.Errorf("cut inside the run: % x", b)
	}
	if b := truncateMixed([]byte{0x81, 0x05}, 5); !bytes.Equal(b,
		[]byte{0x81, 0x40}) {
		t.Errorf("control byte kept: % x", b)
	}
	// A single-byte custom page still blanks SO/SI.
	if b, _ := encodeCells(upperOnly{}, "a", 5); b[0] != 0xc1 {
		t.Errorf("% x", b)
	}
}

// HandleScreenOpts passes NoDataKeys through and calls PostSendCallback on
// every redraw; HandleScreen keeps a zero PF mask and exit keys keep
// their field values, as in go3270.
func TestHandleScreenOptsNoDataAndCallback(t *testing.T) {
	conn, term, _ := startFake(t, fake5250.Options{CheckFields: true})
	s := append(Screen{}, mandatoryScreen...)
	s = append(s, Field{Row: 21, Col: 0, Name: "err"})
	calls := 0
	type result struct {
		r   Response
		err error
	}
	done := make(chan result, 1)
	go func() {
		r, err := HandleScreenOpts(s, nil, nil, []AID{AIDEnter},
			[]AID{AIDPF3}, "err", conn, ScreenOpts{
				CursorRow: 0, CursorCol: 11,
				NoDataKeys: []AID{AIDPF3, AIDPF12},
				PostSendCallback: func(d any) error {
					if d.(string) == "tag" {
						calls++
					}
					return nil
				},
				CallbackData: "tag",
			})
		done <- result{r, err}
	}()
	waitInput(t, term)
	if h := term.Header(); len(h) != 7 || h[5] != 0x08 || h[6] != 0x04 {
		t.Errorf("SOH header % x", h)
	}
	// An unknown key redraws the screen. Clear carries no data, so the
	// empty mandatory field doesn't block it.
	if err := term.PressAID(byte(AIDClear)); err != nil {
		t.Fatal(err)
	}
	waitInput(t, term)
	rowHas(t, term, 21, "Clear: unknown key")
	term.TypeAt(0, 11, "x") // the mask doesn't skip the mandatory check
	if err := term.PressAID(byte(AIDPF3)); err != nil {
		t.Fatalf("masked exit key blocked: %v", err)
	}
	r := <-done
	if r.err != nil || r.r.AID != AIDPF3 || len(r.r.Values) != 0 {
		t.Fatalf("%+v %v", r.r, r.err)
	}
	if calls != 2 {
		t.Errorf("callback called %d times, want 2", calls)
	}

	// HandleScreen: zero mask, and the exit key returns the values.
	conn2, term2, _ := startFake(t, fake5250.Options{})
	go func() {
		r, err := HandleScreen(s, nil, nil, []AID{AIDEnter},
			[]AID{AIDPF3}, "err", 0, 11, conn2)
		done <- result{r, err}
	}()
	waitInput(t, term2)
	if h := term2.Header(); len(h) != 7 || h[4] != 0 || h[5] != 0 ||
		h[6] != 0 {
		t.Errorf("HandleScreen sent a PF mask: % x", h)
	}
	term2.TypeAt(0, 11, "kept")
	term2.PressAID(byte(AIDPF3))
	if r := <-done; r.err != nil || r.r.AID != AIDPF3 ||
		r.r.Values["name"] != "kept" {
		t.Fatalf("%+v", r)
	}
}

// dbcsCustom is a custom page that declares itself DBCS.
type dbcsCustom struct{ upperOnly }

func (dbcsCustom) DBCS() bool { return true }

func TestIsDBCS(t *testing.T) {
	if IsDBCS(Codepage037()) || IsDBCS(nil) || IsDBCS(upperOnly{}) {
		t.Error("single-byte page reported as DBCS")
	}
	if !IsDBCS(dbcsCustom{}) {
		t.Error("custom DBCS() method ignored")
	}
	for _, cp := range []Codepage{Codepage930(), Codepage939(),
		Codepage933(), Codepage935(), Codepage937()} {
		if cp != nil && !IsDBCS(cp) {
			t.Errorf("%s not DBCS", cp.ID())
		}
	}
}

func TestIdeographicFCW(t *testing.T) {
	cp := Codepage930()
	if cp == nil {
		t.Skip("CP930 not available")
	}
	s := Screen{
		{Row: 0, Col: 0, Write: true, Name: "open", Length: 10},
		{Row: 1, Col: 0, Write: true, Name: "only", Length: 10,
			DBCS: DBCSOnly},
		{Row: 2, Col: 0, Write: true, Name: "either", Length: 10,
			DBCS: DBCSEither},
		{Row: 3, Col: 0, Write: true, Name: "none", Length: 10,
			DBCS: DBCSNone},
		{Row: 4, Col: 0, Write: true, Name: "num", Length: 5,
			NumericOnly: true},
	}
	want := [][]uint16{{0x8280}, {0x8200}, {0x8240}, nil, nil}

	conn, term, _ := startFake(t, fake5250.Options{TermType: "IBM-5555-C01",
		Codec: cp.(fake5250.Codec)})
	ch := showAsync(conn, s, map[string]string{"open": "a日本"},
		ScreenOpts{Codepage: cp})
	waitInput(t, term)
	checkScreen(t, term)
	fields := term.Fields()
	if len(fields) != len(want) {
		t.Fatalf("%d fields", len(fields))
	}
	for i, f := range fields {
		if len(f.FCWs) != len(want[i]) ||
			(len(want[i]) == 1 && f.FCWs[0] != want[i][0]) {
			t.Errorf("%s: FCWs %x, want %x", s[i].Name, f.FCWs, want[i])
		}
	}
	term.PressAID(byte(AIDEnter))
	if r := waitResult(t, ch); r.Values["open"] != "a日本" {
		t.Errorf("mixed value %q", r.Values["open"])
	}

	// Never on a single-byte page.
	data, _, _ := mustBuild(t, s, nil, ScreenOpts{})
	if bytes.Contains(data, []byte{0x82, 0x80}) ||
		bytes.Contains(data, []byte{0x82, 0x00}) {
		t.Errorf("ideographic FCW on CP037: % x", data)
	}

	// Explicit DBCS type on a numeric field is an error.
	_, _, _, err := buildScreen(Screen{{Row: 0, Col: 0, Write: true,
		Name: "n", Length: 4, Signed: true, DBCS: DBCSOpen}}, nil,
		ScreenOpts{Codepage: cp}, cp)
	if err == nil || !strings.Contains(err.Error(), "numeric") {
		t.Errorf("got %v", err)
	}
	if _, _, _, err := buildScreen(Screen{{Row: 0, Col: 0, Write: true,
		Name: "n", Length: 4, DBCS: DBCSType(9)}}, nil, ScreenOpts{},
		defaultCodepage); err == nil {
		t.Error("unknown DBCS type accepted")
	}
}
