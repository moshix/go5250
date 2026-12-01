package main

import (
	"testing"
	"time"

	"github.com/moshix/go5250"
	"github.com/moshix/go5250/internal/fake5250"
	"github.com/moshix/go5250/internal/screentest"
)

func TestScreensFit(t *testing.T) {
	long := screentest.Long(200)
	status := map[string]string{fStatus: fit(nil, long, 77)}

	screentest.Check(t, "matrix", matrixScreen(), status, 24, 80)

	in := map[string]string{fStatus: fit(nil, long, 77)}
	for _, o := range options {
		in[o.name] = long
	}
	in["signed"] = "-99999999999"
	screentest.Check(t, "inputs", inputScreen(), in, 24, 80)

	for _, aid := range []go5250.AID{go5250.AIDEnter,
		go5250.AIDRecordBackspace, go5250.AIDPF24} {
		vals := map[string]string{}
		for _, o := range options {
			vals[o.name] = long
		}
		screentest.Check(t, "results", resultScreen(go5250.Response{
			AID: aid, Row: 23, Col: 79, Values: vals}, nil), status, 24, 80)
	}
	screentest.Check(t, "results, nothing sent",
		resultScreen(go5250.Response{}, nil), status, 24, 80)
}

// matrixCell returns the position of a sample's attribute.
func matrixCell(colorIdx, styleIdx int) (int, int) {
	return matrixFirst + colorIdx*matrixSpacing, matrixCol + styleIdx*matrixStep
}

func TestEndToEnd(t *testing.T) {
	conn, term := screentest.NewTerminal(t, fake5250.Options{})
	done := make(chan error, 1)
	go func() { done <- serve(conn) }()

	step := func(text string) {
		t.Helper()
		screentest.WaitText(t, term, text)
		screentest.WaitReady(t, term)
		screentest.CheckTerminal(t, term)
	}

	step("Field colours and highlights")
	// A few attribute bytes, including the mapped combinations.
	for _, c := range []struct {
		color, style int
		attr         byte
		what         string
	}{
		{0, 0, 0x20, "default plain"},
		{0, 1, 0x2a, "default blink -> red blink"},
		{1, 1, 0x21, "green blink -> green reverse"},
		{0, 4, 0x30, "default colsep -> turquoise"},
		{3, 4, 0x28, "red colsep -> plain red"},
		{0, 5, 0x22, "default intense -> white"},
		{3, 5, 0x28, "red intense -> red"},
		{6, 6, 0x3f, "pink hidden"},
		{7, 3, 0x3e, "blue underscore"},
	} {
		r, col := matrixCell(c.color, c.style)
		if got := term.Cell(r, col); got != c.attr {
			t.Errorf("%s: attribute %02x, want %02x", c.what, got, c.attr)
		}
		// The library closes every sample that isn't plain already with
		// a normal attribute.
		if got := term.Cell(r, col+1+sampleLen); c.attr != 0x20 &&
			got != 0x20 {
			t.Errorf("%s: ending attribute %02x", c.what, got)
		}
	}
	if a := term.Cell(20, 1); a != 0x38 {
		t.Errorf("AttributeOnly pink: %02x", a)
	}
	screentest.RowHas(t, term, 20, "PositionOnly text inherits it.")

	screentest.Press(t, term, go5250.AIDPF8)
	step("Input field options")
	for _, f := range term.Fields() {
		want := implicitLen
		if f.Row == firstInputRow+len(options)-1 {
			want = 5
		}
		if f.Length != want {
			t.Errorf("field on row %d: length %d, want %d", f.Row,
				f.Length, want)
		}
	}
	if n := len(term.Fields()); n != len(options) {
		t.Fatalf("%d input fields, want %d", n, len(options))
	}

	// Page flip: back and forth.
	screentest.Press(t, term, go5250.AIDPF7)
	step("Field colours and highlights")
	screentest.Press(t, term, go5250.AIDPF8)
	step("Input field options")

	row := func(name string) int {
		for i, o := range options {
			if o.name == name {
				return firstInputRow + i
			}
		}
		t.Fatalf("no option %q", name)
		return 0
	}
	typed := map[string]string{
		"plain":  "hello",
		"signed": "-42",
		"upper":  "abc",
		"hidden": "secret",
		"keep":   "  x",
		"length": "12345",
	}
	for name, text := range typed {
		screentest.TypeAt(t, term, row(name), inputCol+1, text)
	}
	screentest.Press(t, term, go5250.AIDEnter)

	step("Values returned")
	for name, want := range map[string]string{
		"plain":  `"hello"`,
		"signed": `"-42"`,
		"upper":  `"ABC"`, // Uppercase field
		"hidden": `"secret"`,
		"keep":   `"  x"`, // KeepSpaces: leading blanks kept
		"length": `"12345"`,
		"digits": `""`,
	} {
		screentest.RowHas(t, term, row(name), want)
	}

	// Back to the fields: the input is still there, and the negative
	// number is laid out with its sign in the sign cell.
	screentest.Press(t, term, go5250.AIDEnter)
	step("Input field options")
	screentest.RowHas(t, term, row("plain"), "hello")
	screentest.RowHas(t, term, row("signed"), "42-")
	screentest.Press(t, term, go5250.AIDEnter)
	step("Values returned")
	screentest.RowHas(t, term, row("signed"), `"-42"`)

	screentest.Press(t, term, go5250.AIDPF5)
	step("PF5 is not used on this page.")

	screentest.Press(t, term, go5250.AIDPF3)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(screentest.WaitTime):
		t.Fatal("no exit after F3")
	}
}
