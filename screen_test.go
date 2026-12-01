package go5250

import (
	"bytes"
	"strings"
	"testing"
)

func mustBuild(t *testing.T, s Screen, values map[string]string,
	opts ScreenOpts) ([]byte, byte, *layout) {

	t.Helper()
	data, op, lay, err := buildScreen(s, values, opts,
		cpOrDefault(opts.Codepage))
	if err != nil {
		t.Fatal(err)
	}
	return data, op, lay
}

func hexEq(t *testing.T, got, want []byte) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Fatalf("got  % x\nwant % x", got, want)
	}
}

func TestFullScreenGolden(t *testing.T) {
	s := Screen{
		{Row: 0, Col: 0, Content: "Name:"},
		{Row: 0, Col: 6, Write: true, Name: "name"},
		{Row: 1, Col: 0, Content: "x", Color: Red},
	}
	data, op, lay := mustBuild(t, s, nil,
		ScreenOpts{CursorRow: 0, CursorCol: 7})
	hexEq(t, data, []byte{
		0x04, 0x40, // clear unit
		0x04, 0x11, 0x00, 0x08, // WTD, unlock
		0x01, 0x07, 0x00, 0x00, 0x00, 0x18, 0x00, 0x00, 0x00, // SOH
		0x11, 0x01, 0x01, 0x20, 0xd5, 0x81, 0x94, 0x85, 0x7a, // Name:
		0x11, 0x01, 0x07, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x49, // SF len 73
		0x11, 0x02, 0x01, 0x28, 0xa7, 0x20, // red x, back to normal
		0x13, 0x01, 0x08, // IC
		0x04, 0x52, 0x00, 0x08, // read MDT, unlock
	})
	if op != OpPutGet {
		t.Errorf("opcode %02x", op)
	}
	if len(lay.inputs) != 1 || lay.inputs[0].addr != 7 ||
		lay.inputs[0].length != 73 || lay.byAddr[7] != 0 {
		t.Errorf("layout %+v", lay)
	}
}

func TestWideScreenGolden(t *testing.T) {
	dev := &deviceInfo{rows: 27, cols: 132}
	s := Screen{
		{Row: 26, Col: 0, Content: "A"},
		{Row: 0, Col: 0, Write: true, Name: "f", Length: 5},
		{Row: 40, Col: 0, Content: "off screen"},
	}
	data, _, _ := mustBuild(t, s, nil, ScreenOpts{AltScreen: dev,
		CursorRow: 99})
	hexEq(t, data, []byte{
		0x04, 0x20, 0x00,
		0x04, 0x11, 0x00, 0x08,
		0x01, 0x07, 0x00, 0x00, 0x00, 0x1b, 0x00, 0x00, 0x00,
		0x11, 0x01, 0x01, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x05,
		0x11, 0x1b, 0x01, 0x20, 0xc1,
		0x13, 0x01, 0x01,
		0x04, 0x52, 0x00, 0x08,
	})
}

func TestNoClearGolden(t *testing.T) {
	s := Screen{{Row: 5, Col: 30, Color: Yellow, Intense: true,
		Content: "12:00:00"}}
	data, op, _ := mustBuild(t, s, nil,
		ScreenOpts{NoClear: true, NoResponse: true})
	hexEq(t, data, []byte{0x04, 0x11, 0x00, 0x00, 0x11, 0x06, 0x1f, 0x32,
		0xf1, 0xf2, 0x7a, 0xf0, 0xf0, 0x7a, 0xf0, 0xf0, 0x20})
	if op != OpOutputOnly {
		t.Errorf("opcode %02x", op)
	}

	// With a Write field: SF, CC2 unlock, and a read when waiting.
	s = Screen{{Row: 2, Col: 0, Write: true, Name: "a", Length: 3,
		Content: "ab"}}
	data, op, _ = mustBuild(t, s, map[string]string{"a": "xy"},
		ScreenOpts{NoClear: true})
	hexEq(t, data, []byte{0x04, 0x11, 0x00, 0x08,
		0x11, 0x03, 0x01, 0x1d, 0x48, 0x00, 0x20, 0x00, 0x03, 0xa7, 0xa8,
		0x04, 0x52, 0x00, 0x08})
	if op != OpPutGet {
		t.Errorf("opcode %02x", op)
	}
}

func TestFieldFFW(t *testing.T) {
	f := Field{Write: true, Signed: true, Dup: true, Mandatory: true,
		Uppercase: true, FieldExit: true, AutoEnter: true, ZeroFill: true}
	b1, b2 := fieldFFW(&f)
	if b1 != 0x5f || b2 != 0xed {
		t.Errorf("got %02x %02x", b1, b2)
	}
	f = Field{Write: true, DigitsOnly: true, RightAdjust: true}
	if b1, b2 = fieldFFW(&f); b1 != 0x4d || b2 != 0x06 {
		t.Errorf("got %02x %02x", b1, b2)
	}
	f = Field{Write: true, NumericOnly: true, MandatoryFill: true}
	if b1, b2 = fieldFFW(&f); b1 != 0x4b || b2 != 0x07 {
		t.Errorf("got %02x %02x", b1, b2)
	}
}

func TestFieldLengths(t *testing.T) {
	cases := []struct {
		name   string
		screen Screen
		want   []int
	}{
		{"explicit", Screen{{Row: 3, Col: 10, Write: true, Name: "a",
			Length: 7}}, []int{7}},
		{"to end of screen", Screen{{Row: 23, Col: 70, Write: true,
			Name: "a"}}, []int{8}},
		{"to next field", Screen{
			{Row: 2, Col: 20, Write: true, Name: "a"},
			{Row: 3, Col: 0, Content: "next"},
			{Row: 3, Col: 5, Write: true, Name: "b"},
			{Row: 3, Col: 10, AttributeOnly: true},
		}, []int{59, 4}},
		{"next attribute right after the end", Screen{
			{Row: 0, Col: 0, Write: true, Name: "a", Length: 5},
			{Row: 0, Col: 6, Write: true, Name: "b", Length: 5},
		}, []int{5, 5}},
	}
	for _, c := range cases {
		items, err := placeFields(c.screen, nil, 24, 80)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got []int
		for _, it := range items {
			if it.isInput() {
				got = append(got, it.length)
			}
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: got %v want %v", c.name, got, c.want)
			}
		}
	}
}

func TestFieldValidation(t *testing.T) {
	many := Screen{}
	for i := 0; i < 128; i++ {
		many = append(many, Field{Row: i / 8, Col: i % 8 * 10, Write: true,
			Name: "f", Length: 2})
	}
	cases := []struct {
		name   string
		screen Screen
		msg    string
	}{
		{"adjacent", Screen{{Row: 0, Col: 5, Write: true, Name: "a"},
			{Row: 0, Col: 6, Content: "x"}}, "at least 1"},
		{"overlap", Screen{{Row: 0, Col: 0, Write: true, Name: "a",
			Length: 10}, {Row: 0, Col: 5, Content: "x"}}, "overlaps"},
		{"past end", Screen{{Row: 23, Col: 75, Write: true, Name: "a",
			Length: 10}}, "past the end"},
		{"signed too short", Screen{{Row: 0, Col: 0, Write: true,
			Name: "a", Length: 1, Signed: true}}, "at least 2"},
		{"same position", Screen{{Row: 1, Col: 1, Content: "x"},
			{Row: 1, Col: 1, Write: true, Name: "a"}}, "same position"},
		{"fill conflict", Screen{{Row: 0, Col: 0, Write: true, Name: "a",
			RightAdjust: true, ZeroFill: true}}, "mutually exclusive"},
		{"no room", Screen{{Row: 23, Col: 79, Write: true, Name: "a"}},
			"no room"},
		{"negative length", Screen{{Row: 0, Col: 0, Write: true,
			Name: "a", Length: -1}}, "negative"},
		{"wrap to 0,0", Screen{{Row: 0, Col: 0, Content: "x"},
			{Row: 23, Col: 70, Write: true, Name: "a", Length: 9}},
			"last screen cell"},
		{"last cell, nothing at 0,0", Screen{{Row: 23, Col: 70,
			Write: true, Name: "a", Length: 9}}, "last screen cell"},
		{"too many", many, "more than 127"},
	}
	for _, c := range cases {
		_, _, _, err := buildScreen(c.screen, nil, ScreenOpts{},
			defaultCodepage)
		if err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.msg)
		}
	}
}

func TestContentTruncation(t *testing.T) {
	s := Screen{
		{Row: 0, Col: 0, Write: true, Name: "a", Length: 3,
			Content: "abcdef"},
		{Row: 23, Col: 76, Content: "WXYZ"},
	}
	data, _, _ := mustBuild(t, s, nil, ScreenOpts{NoClear: true,
		NoResponse: true})
	if !bytes.Contains(data, []byte{0x00, 0x03, 0x81, 0x82, 0x83, 0x11}) {
		t.Errorf("input not cut to 3 cells: % x", data)
	}
	// Attribute in col 76, text in 77..79: only three characters fit.
	if !bytes.HasSuffix(data, []byte{0x20, 0xe6, 0xe7, 0xe8}) {
		t.Errorf("output not cut at screen end: % x", data)
	}
}

// DBCS text is measured in cells: each double-byte character takes two,
// and SO/SI take one each.
func TestDBCSFieldCells(t *testing.T) {
	cp := Codepage930()
	if cp == nil {
		t.Skip("CP930 not available")
	}
	s := Screen{
		{Row: 0, Col: 0, Write: true, Name: "a", Length: 6,
			Content: "日本語"},
		{Row: 1, Col: 0, Content: "日本"},
		{Row: 1, Col: 7, Write: true, Name: "b"},
	}
	data, _, lay := mustBuild(t, s, nil, ScreenOpts{Codepage: cp,
		NoClear: true, NoResponse: true})
	// Field a: SO + 2 DBCS chars + SI = 6 cells; the third char is dropped.
	enc := cp.Encode("日本")
	if len(enc) != 6 || enc[0] != 0x0e || enc[5] != 0x0f {
		t.Fatalf("unexpected encoding % x", enc)
	}
	// On a DBCS page the alphanumeric field gets the ideographic open FCW.
	sf := append([]byte{0x1d, 0x48, 0x00, 0x82, 0x80, 0x20, 0x00, 0x06},
		enc...)
	sf = append(sf, 0x11)
	if !bytes.Contains(data, sf) {
		t.Errorf("DBCS field content not cut to 6 cells:\n% x", data)
	}
	// Field b's length depends only on positions: from col 8 to the end.
	if got := lay.inputs[1].length; got != 24*80-1-(80+8) {
		t.Errorf("length of b: %d", got)
	}
	if n := cp.(cellCoder).Cells("日本語"); n != 8 {
		t.Errorf("cells %d", n)
	}
}
