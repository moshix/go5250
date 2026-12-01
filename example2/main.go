// Command example2 shows every way go5250 can format a field, so you can see
// what each one looks like on your terminal or emulator.
//
// Page 1 is a matrix of every Color against every Highlight, plus Intense
// and Hidden, and a line showing AttributeOnly and PositionOnly. Page 2
// (F8 from page 1, F7 to go back) has one input field for each field
// format word option. Enter on page 2 shows what the terminal sent back
// for every field.
//
// A 5250 has no separate colour and highlight attributes: one attribute
// byte per field picks from 32 fixed combinations (see attr.go in the
// library for the full table). Some Color x Highlight pairs therefore
// don't exist and the library picks the closest one; the comments on
// matrixScreen say which. On a monochrome display the same bytes are read
// as plain highlight bits, so the matrix looks different there.
//
// Run it with
//
//	go run ./example2 -port 2300
//
// and connect a TN5250 client ("tn5250 localhost:2300").
package main

import (
	"flag"
	"fmt"
	"log"
	"net"

	"github.com/moshix/go5250"
)

func main() {
	port := flag.Int("port", 2300, "TCP port to listen on")
	flag.Parse()

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			if err := serve(conn); err != nil {
				log.Printf("%s: %v", conn.RemoteAddr(), err)
			}
		}()
	}
}

// serve runs one connection.
func serve(conn net.Conn) error {
	defer conn.Close()
	defer go5250.Forget(conn)

	dev, err := go5250.NegotiateTelnet(conn)
	if err != nil {
		return err
	}
	return run(conn, dev.Codepage())
}

// page is which screen is up.
type page int

const (
	pageMatrix page = iota
	pageInputs
	pageResults
)

// run flips between the pages until F3. It uses plain ShowScreenOpts
// calls; the input values live in this loop so they survive a trip to
// the results page and back.
func run(conn net.Conn, cp go5250.Codepage) error {
	cur := pageMatrix
	inputs := map[string]string{} // what page 2 shows
	var last go5250.Response      // what page 3 shows
	status := ""

	for {
		var screen go5250.Screen
		values := map[string]string{fStatus: fit(cp, status, 77)}
		crow, ccol := 0, 0
		switch cur {
		case pageMatrix:
			screen = matrixScreen()
		case pageInputs:
			screen = inputScreen()
			// Earlier input goes back as it came. The library lays a
			// Signed value like "-42" out itself: digits right-adjusted,
			// '-' in the sign cell.
			for k, v := range inputs {
				values[k] = v
			}
			crow, ccol = firstInputRow, inputCol+1
		case pageResults:
			screen = resultScreen(last, cp)
		}
		status = ""

		resp, err := go5250.ShowScreenOpts(screen, values, conn,
			go5250.ScreenOpts{CursorRow: crow, CursorCol: ccol,
				Codepage: cp})
		if err != nil {
			return err
		}

		switch {
		case resp.AID == go5250.AIDPF3:
			return nil
		case resp.AID == go5250.AIDClear:
			// Redraw the same page.
		case cur == pageMatrix && resp.AID == go5250.AIDPF8:
			cur = pageInputs
		case cur == pageInputs && resp.AID == go5250.AIDPF7:
			inputs = resp.Values // keep the input for later
			cur = pageMatrix
		case cur == pageInputs && resp.AID == go5250.AIDEnter:
			inputs = resp.Values
			last = resp
			cur = pageResults
		case cur == pageResults && (resp.AID == go5250.AIDEnter ||
			resp.AID == go5250.AIDPF12 || resp.AID == go5250.AIDPF7):
			cur = pageInputs
		case resp.AID == go5250.AIDEnter:
			// Enter on the matrix just redraws.
		default:
			status = go5250.AIDtoString(resp.AID) + " is not used on " +
				"this page."
		}
	}
}

const fStatus = "status"

// fit cuts s to at most n screen cells of code page cp (nil: the
// default). Cells rather than characters: on a DBCS code page a
// double-byte character takes two cells and each shift byte one.
func fit(cp go5250.Codepage, s string, n int) string {
	r := []rune(s)
	for len(r) > 0 && go5250.Cells(cp, string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

// --- page 1: colours and highlights ----------------------------------------

var colors = []struct {
	name  string
	color go5250.Color
}{
	{"Default", go5250.DefaultColor},
	{"Green", go5250.Green},
	{"White", go5250.White},
	{"Red", go5250.Red},
	{"Turquoise", go5250.Turquoise},
	{"Yellow", go5250.Yellow},
	{"Pink", go5250.Pink},
	{"Blue", go5250.Blue},
}

// style is one column of the matrix.
type style struct {
	name string
	set  func(*go5250.Field)
}

var styles = []style{
	{"Plain", func(f *go5250.Field) {}},
	{"Blink", func(f *go5250.Field) { f.Highlighting = go5250.Blink }},
	{"Reverse", func(f *go5250.Field) { f.Highlighting = go5250.ReverseVideo }},
	{"Underscr", func(f *go5250.Field) { f.Highlighting = go5250.Underscore }},
	{"ColSep", func(f *go5250.Field) { f.Highlighting = go5250.ColumnSeparator }},
	{"Intense", func(f *go5250.Field) { f.Intense = true }},
	{"Hidden", func(f *go5250.Field) { f.Hidden = true }},
}

// Matrix geometry. Sample s of a row has its attribute in column
// matrixCol+s*matrixStep, its text in the next sampleLen columns and the
// library's ending attribute right after the text. The last sample ends
// at 12+6*9+7 = 73.
const (
	matrixCol     = 12
	matrixStep    = 9
	sampleLen     = 6
	matrixHdrRow  = 3
	matrixFirst   = 4
	matrixSpacing = 2 // a blank row between colours keeps underscores apart
	sampleText    = "Abc123"
)

// matrixScreen builds page 1.
//
// Where 5250 has no attribute for a combination, the library maps it (the
// rules are in fieldAttribute in attr.go):
//   - Blink exists only in red. Default colour + Blink becomes red blink;
//     any other explicit colour + Blink becomes that colour in reverse
//     image.
//   - Column separators exist only in turquoise and yellow (which always
//     have them). Default + ColSep becomes turquoise with separators;
//     green, white, red, pink and blue ignore the request.
//   - Intense has no bit of its own on colour displays: default and green
//     turn white, every other colour stays as it is.
//   - Hidden picks the non-display byte of the colour's group: the text is
//     there but invisible.
//
// An attribute on a 5250 lasts until the next attribute byte. The library
// ends each sample's look with a normal attribute (0x20) in the cell
// after its text, so the colour doesn't run on into the gap.
func matrixScreen() go5250.Screen {
	s := go5250.Screen{
		{Row: 0, Col: 1, Intense: true, Content: "Field colours and " +
			"highlights"},
		{Row: 0, Col: 56, Content: "Page 1 of 2"},
		{Row: 1, Col: 1, Content: "Each sample is the same text with " +
			"one Color and one option."},
	}
	for i, st := range styles {
		s = append(s, go5250.Field{Row: matrixHdrRow,
			Col: matrixCol + i*matrixStep, Color: go5250.White,
			Content: st.name})
	}
	for r, c := range colors {
		row := matrixFirst + r*matrixSpacing
		s = append(s, go5250.Field{Row: row, Col: 1, Content: c.name})
		for i, st := range styles {
			col := matrixCol + i*matrixStep
			f := go5250.Field{Row: row, Col: col, Color: c.color,
				Content: sampleText}
			st.set(&f)
			s = append(s, f)
		}
	}

	// AttributeOnly writes only an attribute (Color and Highlighting
	// count, nothing else) and then its Content, with no ending attribute.
	// A PositionOnly field has no attribute at all, so its text takes on
	// whatever attribute is to its left: here the pink from the
	// AttributeOnly field. The empty field after it ends the pink.
	s = append(s,
		go5250.Field{Row: 20, Col: 1, AttributeOnly: true,
			Color: go5250.Pink, Content: "AttributeOnly sets pink,"},
		go5250.Field{Row: 20, Col: 27, PositionOnly: true,
			Content: "PositionOnly text inherits it."},
		go5250.Field{Row: 20, Col: 57}, // back to normal
		go5250.Field{Row: 21, Col: 0, Name: fStatus, Color: go5250.Red},
		go5250.Field{Row: 22, Col: 1, Content: "F8=Input fields   F3=Exit"},
	)
	return s
}

// --- page 2: input field options --------------------------------------------

// option is one input field of page 2.
type option struct {
	name  string // field name
	label string
	desc  string
	set   func(*go5250.Field)
}

// Input field geometry: the label in columns 2..21, the field attribute in
// 23 and the description's attribute in 36. Fields without a Length run
// up to the next field's attribute, so they get columns 24..35 (12 cells).
const (
	firstInputRow = 2
	inputCol      = 23
	descCol       = 36
	implicitLen   = descCol - inputCol - 1
)

// The shift/edit options (NumericOnly, DigitsOnly, Signed) share one
// three-bit code in the field format word, so only one applies; if a
// field asks for several the library uses Signed, then DigitsOnly, then
// NumericOnly. RightAdjust, ZeroFill and MandatoryFill share another code
// and together are rejected with an error.
var options = []option{
	{"plain", "Plain", "anything; trimmed on return",
		func(f *go5250.Field) {}},
	{"numeric", "NumericOnly", "digits + - , . and blank",
		func(f *go5250.Field) { f.NumericOnly = true }},
	{"digits", "DigitsOnly", "0-9 only",
		func(f *go5250.Field) { f.DigitsOnly = true }},
	{"signed", "Signed", "number; Field- makes it negative",
		func(f *go5250.Field) { f.Signed = true }},
	{"upper", "Uppercase", "letters become capitals",
		func(f *go5250.Field) { f.Uppercase = true }},
	{"mandatory", "Mandatory", "Enter refused until you type here",
		func(f *go5250.Field) { f.Mandatory = true }},
	{"mfill", "MandatoryFill", "once started, fill it completely",
		func(f *go5250.Field) { f.MandatoryFill = true }},
	{"radj", "RightAdjust", "Field Exit right-adjusts, blank fill",
		func(f *go5250.Field) { f.RightAdjust = true }},
	{"zfill", "ZeroFill", "Field Exit right-adjusts, zero fill",
		func(f *go5250.Field) { f.ZeroFill = true }},
	{"fexit", "FieldExit", "must be left with Field Exit",
		func(f *go5250.Field) { f.FieldExit = true }},
	{"autoenter", "AutoEnter", "leaving it sends Enter by itself",
		func(f *go5250.Field) { f.AutoEnter = true }},
	{"dup", "Dup", "the Dup key is allowed here",
		func(f *go5250.Field) { f.Dup = true }},
	{"hidden", "Hidden", "non-display, for passwords",
		func(f *go5250.Field) { f.Hidden = true }},
	{"keep", "KeepSpaces", "leading and trailing blanks kept",
		func(f *go5250.Field) { f.KeepSpaces = true }},
	{"length", "Length 5", "explicit Length; no neighbour needed",
		func(f *go5250.Field) { f.Length = 5 }},
}

// label pads a name with IBM style leader dots: "Plain . . . . . . .".
// The text takes columns 2..20.
func label(name string) string {
	s := name
	for len(s) < 18 {
		s += " ."
	}
	return fit(nil, s, 19)
}

// inputScreen builds page 2.
func inputScreen() go5250.Screen {
	s := go5250.Screen{
		{Row: 0, Col: 1, Intense: true, Content: "Input field options"},
		{Row: 0, Col: 56, Content: "Page 2 of 2"},
	}
	for i, o := range options {
		row := firstInputRow + i
		f := go5250.Field{Row: row, Col: inputCol, Name: o.name,
			Write: true, Highlighting: go5250.Underscore}
		o.set(&f)
		s = append(s,
			go5250.Field{Row: row, Col: 1, Content: label(o.label)},
			f,
			go5250.Field{Row: row, Col: descCol, Content: o.desc})
	}
	return append(s,
		go5250.Field{Row: 18, Col: 1, Content: "Type into any fields and " +
			"press Enter. The Mandatory field must"},
		go5250.Field{Row: 19, Col: 1, Content: "be typed into first, or " +
			"the terminal refuses Enter."},
		go5250.Field{Row: 21, Col: 0, Name: fStatus, Color: go5250.Red},
		go5250.Field{Row: 22, Col: 1,
			Content: "Enter=Show values   F7=Colours   F3=Exit"},
	)
}

// --- page 3: what came back --------------------------------------------------

// resultScreen shows the values of an Enter on page 2. cp is the
// terminal's code page, for measuring what the operator typed.
func resultScreen(resp go5250.Response, cp go5250.Codepage) go5250.Screen {
	s := go5250.Screen{
		{Row: 0, Col: 1, Intense: true, Content: "Values returned"},
		{Row: 0, Col: 40, Content: fmt.Sprintf("AID %s, cursor %d,%d",
			fit(cp, go5250.AIDtoString(resp.AID), 10), resp.Row, resp.Col)},
	}
	for i, o := range options {
		row := firstInputRow + i
		v, ok := resp.Values[o.name]
		shown := "(not sent)"
		if ok {
			// Quotes make the kept blanks of KeepSpaces visible.
			shown = `"` + fit(cp, v, 40) + `"`
		}
		s = append(s,
			go5250.Field{Row: row, Col: 1, Content: label(o.label)},
			// White, not yellow or turquoise: those always have column
			// separators, which would show on the blank cells after the
			// text up to the next row's attribute.
			go5250.Field{Row: row, Col: inputCol, Color: go5250.White,
				Content: shown})
	}
	return append(s,
		go5250.Field{Row: 21, Col: 0, Name: fStatus, Color: go5250.Red},
		go5250.Field{Row: 22, Col: 1,
			Content: "Enter=Back to the fields   F12=Cancel   F3=Exit"},
	)
}
