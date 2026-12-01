package go5250

import (
	"errors"
	"strings"
	"testing"
)

func testLayout(t testing.TB, s Screen) *layout {
	t.Helper()
	items, err := placeFields(s, nil, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	var b Builder
	return buildFields(&b, items, 24, 80, defaultCodepage)
}

var respScreen = Screen{
	{Row: 0, Col: 6, Write: true, Name: "name", Length: 10},
	{Row: 2, Col: 10, Write: true, Name: "qty", Length: 6, Signed: true},
	{Row: 4, Col: 0, Write: true, Name: "raw", Length: 6, KeepSpaces: true},
	{Row: 5, Col: 0, Write: true, Name: "num", Length: 4, NumericOnly: true},
}

func enc(s string) []byte { return defaultCodepage.Encode(s) }

func TestParseReadMDTReply(t *testing.T) {
	lay := testLayout(t, respScreen)
	d := []byte{0x05, 0x0a, 0xf1}
	d = append(d, 0x11, 0x01, 0x08)
	d = append(d, enc(" bob ")...)
	d = append(d, 0x11, 0x03, 0x0c)
	d = append(d, enc("  1")...)
	d = append(d, 0xd2) // last digit 2 with negative zone
	d = append(d, 0x11, 0x05, 0x02)
	d = append(d, enc(" a ")...)
	d = append(d, 0x11, 0x06, 0x02) // all-null field: no data
	d = append(d, 0x11, 0x09, 0x09)
	d = append(d, enc("junk")...) // unknown address, ignored

	resp, ok, err := parseResponse(Record{Opcode: OpPutGet, Data: d}, lay,
		defaultCodepage)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if resp.AID != AIDEnter || resp.Row != 4 || resp.Col != 9 {
		t.Errorf("aid/cursor %+v", resp)
	}
	want := map[string]string{"name": "bob", "qty": "-12", "raw": " a ",
		"num": ""}
	if len(resp.Values) != len(want) {
		t.Errorf("values %q", resp.Values)
	}
	for k, v := range want {
		if resp.Values[k] != v {
			t.Errorf("%s = %q, want %q", k, resp.Values[k], v)
		}
	}
}

func TestParseReadInputFormat(t *testing.T) {
	lay := testLayout(t, respScreen)
	d := []byte{0x01, 0x01, 0x00}
	d = append(d, enc("alice     ")...) // name, 10
	d = append(d, enc("  123")...)      // qty, 6 minus the sign cell
	d = append(d, enc("x     ")...)     // raw, 6
	d = append(d, enc("004")...)
	d = append(d, 0xd2) // num, negative
	v := parseFields(d[3:], lay, defaultCodepage)
	if v["name"] != "alice" || v["qty"] != "123" || v["raw"] != "x     " ||
		v["num"] != "-0042" {
		t.Errorf("%+v", v)
	}
}

func TestParseSpecialRecords(t *testing.T) {
	lay := testLayout(t, respScreen)
	cases := []struct {
		rec  Record
		aid  AID
		code int
	}{
		{Record{Opcode: OpPutGet, Data: []byte{1, 1, 0xbd, 0x11, 1, 8,
			0xc1}}, AIDClear, 0},
		{Record{Flags: FlagSRQ}, AIDSysReq, 0},
		{Record{Flags: FlagATN}, AIDAttn, 0},
		{Record{Flags: FlagTRQ}, AIDTestRequest, 0},
		{Record{Flags: FlagHLP, Data: []byte{0x00, 0x05}}, AIDHelpError, 5},
		{Record{Flags: FlagHLP, Data: []byte{0x00, 0x99}}, AIDHelpError, 99},
		{Record{Opcode: OpNoOp, Data: []byte{3, 4, 0xf6}}, AIDPrint, 0},
		{Record{Opcode: OpPutGet, Data: []byte{3, 4, 0xf3}}, AIDHelp, 0},
	}
	for _, c := range cases {
		resp, ok, err := parseResponse(c.rec, lay, defaultCodepage)
		if err != nil || !ok {
			t.Errorf("%+v: %v %v", c.rec, ok, err)
			continue
		}
		if resp.AID != c.aid || resp.ErrorCode != c.code ||
			resp.Values != nil {
			t.Errorf("%+v: got %+v", c.rec, resp)
		}
	}

	// Records that are not answers.
	for _, rec := range []Record{
		{Opcode: OpCancelInvite},
		{Opcode: OpNoOp},
		{Opcode: OpNoOp, Data: []byte{1, 1, 0x99}},
		{Opcode: OpSaveScreen, Data: []byte{4, 0x12}},
	} {
		if _, ok, err := parseResponse(rec, lay, defaultCodepage); ok ||
			err != nil {
			t.Errorf("%+v treated as answer", rec)
		}
	}
}

func TestParseNegativeResponse(t *testing.T) {
	_, ok, err := parseResponse(Record{Flags: FlagERR,
		Data: []byte{0x10, 0x05, 0x01, 0x22}}, nil, defaultCodepage)
	var nr *NegativeResponseError
	if !ok || !errors.As(err, &nr) || nr.Sense != 0x10050122 {
		t.Fatalf("got %v", err)
	}
	if !strings.HasPrefix(nr.Error(), "5250 negative response 10050122: "+
		"invalid row/column address (the terminal rejected") {
		t.Errorf("message %q", nr.Error())
	}
}

// readResponse skips non-answers and returns the AID record that follows.
func TestReadResponseSkips(t *testing.T) {
	server, client := pipe(t)
	lay := testLayout(t, respScreen)
	go func() {
		r1, _ := buildRecord(0, OpCancelInvite, nil)
		r2, _ := buildRecord(0, OpPutGet, []byte{1, 1, 0x33})
		client.Write(append(r1, r2...))
	}()
	resp, err := readResponse(server, lay, defaultCodepage)
	if err != nil || resp.AID != AIDPF3 {
		t.Fatalf("%+v %v", resp, err)
	}
}

func TestAIDtoString(t *testing.T) {
	for aid, s := range map[AID]string{AIDEnter: "Enter", AIDPF1: "PF1",
		AIDPF12: "PF12", AIDPF13: "PF13", AIDPF24: "PF24",
		AIDPageDown: "Roll Up", AIDSysReq: "SysReq", AIDNone: "[none]",
		AID(0x99): "[unknown]"} {
		if got := AIDtoString(aid); got != s {
			t.Errorf("%02x: %q want %q", aid, got, s)
		}
	}
	// Synthetic AIDs never collide with real ones.
	for _, a := range []AID{AIDSysReq, AIDAttn, AIDHelpError,
		AIDTestRequest} {
		if knownAID(byte(a)) {
			t.Errorf("%02x collides", a)
		}
	}
}
