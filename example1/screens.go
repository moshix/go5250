package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/moshix/go5250"
)

// secretEnv are variables whose values are not shown.
var secretEnv = map[string]bool{"IBMSUBSPW": true}

// envVar is one variable to show.
type envVar struct{ Name, Value string }

// view is everything the connection screen shows. It is built from the
// DevInfo once (describe) and then only Light and Status change. Keeping
// it a plain struct lets the tests build screens with any values.
type view struct {
	Rows, Cols int
	TermType   string
	Color      bool
	DBCS       bool
	DevName    string
	Codepage   string
	Env        []envVar
	Idle       string
	Light      bool
	Status     string
	cp         go5250.Codepage // for measuring text; nil means CP037
}

func describe(dev go5250.DevInfo, idle, grace time.Duration) *view {
	rows, cols := dev.AltDimensions()
	v := &view{
		Rows: rows, Cols: cols,
		TermType: dev.TerminalType(),
		Color:    dev.SupportsColor(),
		DBCS:     dev.SupportsDBCS(),
		DevName:  dev.DeviceName(),
		Idle: fmt.Sprintf("notice after %s, disconnect %s later", idle,
			grace),
		cp: dev.Codepage(),
	}
	if cp := dev.Codepage(); cp != nil {
		v.Codepage = cp.ID()
	}
	// EnvNames lists everything the client sent, VAR and USERVAR alike,
	// sorted by name.
	for _, name := range dev.EnvNames() {
		val, _ := dev.Env(name)
		if secretEnv[name] {
			val = fmt.Sprintf("(%d bytes, not shown)", len(val))
		}
		v.Env = append(v.Env, envVar{printable(name), printable(val)})
	}
	return v
}

// printable makes a value safe to show: values like IBMRSEED are binary,
// and control characters can't go into a 5250 data stream as text, so
// those are shown in hex instead.
func printable(s string) string {
	if !utf8.ValidString(s) {
		return fmt.Sprintf("x'%X'", s)
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return fmt.Sprintf("x'%X'", s)
		}
	}
	return s
}

// lastCol is the last column the layout uses: 78 on 80 columns, all of a
// wide screen.
func (v *view) lastCol() int {
	if v.Cols == 80 {
		return 78
	}
	return v.Cols - 1
}

// fit cuts s so it takes at most n screen cells. Cells, not characters:
// on a DBCS code page a double-byte character takes two cells and the
// shift in/out bytes one each.
func (v *view) fit(s string, n int) string { return fitCells(v.cp, s, n) }

// fitCells cuts s to at most n cells of code page cp (nil: the default).
func fitCells(cp go5250.Codepage, s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	for len(r) > 0 && go5250.Cells(cp, string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

// pad fits s into exactly n cells, filling with blanks.
func (v *view) pad(s string, n int) string {
	t := v.fit(s, n)
	return t + strings.Repeat(" ", n-go5250.Cells(v.cp, t))
}

// Rows of the layout. The bottom three rows are the status line, the key
// legend and the terminal's error line.
const (
	envHeaderRow = 11
	envFirstRow  = 12
	valueCol     = 23 // attribute of a value; text from column 24
)

func (v *view) statusRow() int { return v.Rows - 3 }
func (v *view) keysRow() int   { return v.Rows - 2 }

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// infoScreen builds the connection screen for v's size.
func infoScreen(v *view) go5250.Screen {
	last := v.lastCol()
	valueLen := last - valueCol

	size := fmt.Sprintf("%d x %d", v.Rows, v.Cols)
	if v.Cols > 80 {
		size += " (wide model: AltScreen gives us the large screen)"
	}
	cpText := v.Codepage
	if cpText == "" {
		cpText = "not sent, using the default (037)"
	}
	devName := v.DevName
	if devName == "" {
		devName = "(none requested)"
	}

	s := go5250.Screen{
		{Row: 0, Col: 1, Intense: true, Content: "TN5250 connection"},
	}
	for i, kv := range [][2]string{
		{"Terminal type", v.TermType},
		{"Screen size", size},
		{"Colour display", yesNo(v.Color)},
		{"DBCS", yesNo(v.DBCS)},
		{"Device name", devName},
		{"Code page", cpText},
		{"Message light", onOff(v.Light)},
		{"Idle timeout", v.Idle},
	} {
		row := 2 + i
		s = append(s,
			go5250.Field{Row: row, Col: 1, Content: leader(kv[0], 20)},
			go5250.Field{Row: row, Col: valueCol, Color: go5250.White,
				// White text gets an ending attribute after it, so
				// leave one cell for that.
				Content: v.fit(kv[1], valueLen-1)})
	}

	s = append(s, go5250.Field{Row: envHeaderRow, Col: 1,
		Color: go5250.White, Content: fmt.Sprintf(
			"NEW-ENVIRON variables (%d)", len(v.Env))})
	s = append(s, envFields(v)...)

	s = append(s,
		go5250.Field{Row: v.statusRow(), Col: 0, Name: "status",
			Color: go5250.Red, Content: v.fit(v.Status, last-1)},
		go5250.Field{Row: v.keysRow(), Col: 1, Content: v.fit(
			"F3=Exit  F5=Message light  F6=Alarm  F7=Error line  "+
				"Enter=Refresh", last-1)},
	)
	return s
}

// envFields lays the variables out in as many columns of 65 cells as the
// width allows: one on 80 columns, two on 132.
func envFields(v *view) go5250.Screen {
	const colWidth = 65
	last := v.lastCol()
	columns := max((last+1)/colWidth, 1)
	rows := v.statusRow() - envFirstRow
	capacity := rows * columns

	var s go5250.Screen
	if len(v.Env) == 0 {
		return append(s, go5250.Field{Row: envFirstRow, Col: 1,
			Content: "(the client sent none)"})
	}
	shown := v.Env
	if len(shown) > capacity {
		// Leave the last slot for a note about the rest.
		shown = shown[:capacity-1]
	}
	for i, e := range shown {
		row := envFirstRow + i%rows
		col := 1 + (i/rows)*colWidth
		// A column ends just before the next one starts; the last one
		// goes up to the last usable column.
		end := col + colWidth - 2
		if i/rows == columns-1 {
			end = last
		}
		s = append(s,
			go5250.Field{Row: row, Col: col, Content: v.fit(e.Name, 15)},
			go5250.Field{Row: row, Col: col + 16,
				Content: v.fit(e.Value, end-(col+16))})
	}
	if n := len(v.Env) - len(shown); n > 0 {
		i := len(shown)
		s = append(s, go5250.Field{Row: envFirstRow + i%rows,
			Col:     1 + (i/rows)*colWidth,
			Content: fmt.Sprintf("... and %d more", n)})
	}
	return s
}

// leader pads a label with dots, IBM style: "Device name . . . . :".
func leader(label string, width int) string {
	s := label
	for len(s) < width-2 {
		s += " ."
	}
	return s[:min(len(s), width-2)] + " :"
}

// statusScreen is the partial update that changes only the status line.
// The text is padded so it covers whatever the line showed before.
func statusScreen(v *view, text string) go5250.Screen {
	return go5250.Screen{{Row: v.statusRow(), Col: 0, Name: "status",
		Color: go5250.Red, Content: v.pad(text, v.lastCol()-1)}}
}

func byeScreen(cp go5250.Codepage, text string) go5250.Screen {
	return go5250.Screen{
		{Row: 10, Col: 10, Intense: true, Content: fitCells(cp, text, 60)},
	}
}
