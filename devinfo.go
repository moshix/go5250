// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// DevInfo describes the terminal on the other end of a connection, as
// learned by NegotiateTelnet.
//
// A 5250 display has a fixed screen size that depends on its model: 24x80,
// or 27x132 for the wide models. Pass the DevInfo as ScreenOpts.AltScreen to
// use the 27x132 screen on terminals that have one; with a nil AltScreen
// every screen is 24x80, which all 5250 displays support.
type DevInfo interface {
	// AltDimensions returns the size of the terminal's large screen: 27x132
	// for wide models (3477, 3180-2), 24x80 for everything else.
	AltDimensions() (rows, cols int)

	// TerminalType is the TERMINAL-TYPE string the client reported, such
	// as "IBM-3179-2" or "IBM-3477-FC", upper-cased.
	TerminalType() string

	// Codepage is the code page matching the client's NEW-ENVIRON CODEPAGE
	// variable (a CCSID such as 37 or 273), or a default for DBCS terminals
	// that sent none. It is nil when the client didn't say, in which case
	// the global default from SetCodepage applies. Pass it as
	// ScreenOpts.Codepage on every call.
	Codepage() Codepage

	// DeviceName is the DEVNAME the client asked for, or "".
	DeviceName() string

	// Env returns a NEW-ENVIRON variable sent by the client (USER,
	// KBDTYPE, CODEPAGE, CHARSET, IBMRSEED, ...). Both VAR and USERVAR
	// variables are included; names are case sensitive.
	Env(name string) (string, bool)

	// EnvNames lists the names of all NEW-ENVIRON variables the client
	// sent, sorted.
	EnvNames() []string

	// SupportsColor reports whether the terminal model is a colour display.
	SupportsColor() bool

	// SupportsDBCS reports whether the terminal model is a DBCS (5555)
	// display, or the client asked for a DBCS code page.
	SupportsDBCS() bool

	// SupportsGE always returns false: 5250 displays have no graphic
	// escape. It exists so code written against go3270's DevInfo compiles
	// unchanged.
	SupportsGE() bool

	// altDimensions keeps other packages from implementing DevInfo, so the
	// screen size used for addressing always comes from a real negotiation.
	altDimensions() (rows, cols int)
}

type deviceInfo struct {
	rows, cols int
	termtype   string
	codepage   Codepage
	env        map[string]string
	color      bool
	dbcs       bool
}

func (d *deviceInfo) AltDimensions() (rows, cols int) { return d.rows, d.cols }
func (d *deviceInfo) altDimensions() (rows, cols int) { return d.rows, d.cols }
func (d *deviceInfo) TerminalType() string            { return d.termtype }
func (d *deviceInfo) Codepage() Codepage              { return d.codepage }
func (d *deviceInfo) DeviceName() string              { return d.env["DEVNAME"] }
func (d *deviceInfo) SupportsColor() bool             { return d.color }
func (d *deviceInfo) SupportsDBCS() bool              { return d.dbcs }
func (d *deviceInfo) SupportsGE() bool                { return false }

func (d *deviceInfo) EnvNames() []string {
	names := make([]string, 0, len(d.env))
	for k := range d.env {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func (d *deviceInfo) Env(name string) (string, bool) {
	v, ok := d.env[name]
	return v, ok
}

// termModel is one row of the terminal type table.
type termModel struct {
	rows, cols int
	color      bool
	dbcs       bool
}

// knownTerminals lists the display models TN5250 clients commonly report,
// with their screen size and capabilities. Other models of the same
// families are handled by displayFamilies.
var knownTerminals = map[string]termModel{
	"IBM-3179-2":   {24, 80, true, false},
	"IBM-3196-A1":  {24, 80, false, false},
	"IBM-5292-2":   {24, 80, true, false},
	"IBM-5291-1":   {24, 80, false, false},
	"IBM-5251-11":  {24, 80, false, false},
	"IBM-3486-BA":  {24, 80, false, false},
	"IBM-3487-HA":  {24, 80, false, false},
	"IBM-3487-HG":  {24, 80, false, false},
	"IBM-3487-HC":  {24, 80, true, false},
	"IBM-3477-FC":  {27, 132, true, false},
	"IBM-3477-FG":  {27, 132, false, false},
	"IBM-3180-2":   {27, 132, false, false},
	"IBM-5555-C01": {24, 80, true, true},
	"IBM-5555-B01": {24, 80, false, true},
}

// displayFamilies are the 5250 display station families a TN5250 client
// may report (RFC 1205, RFC 2877) and whether the family is a colour
// display. A model of one of these families that isn't in knownTerminals is
// served as a 24x80 screen. Every other type, printers (3812, 5553, ...)
// included, can't run a 5250 display session and is refused.
var displayFamilies = map[string]bool{
	"5251": false, "5291": false, "5292": true, "3179": true,
	"3180": false, "3196": false, "3197": false, "3476": false,
	"3477": false, "3486": false, "3487": false, "3488": false,
	"5555": false,
}

// defaultDBCSCodepage is used for DBCS terminals (IBM-5555-*) that don't
// send CODEPAGE. 930 (Japanese Katakana mixed) is what the 5555 shipped
// with; clients that use another one send CODEPAGE.
const defaultDBCSCodepage = 930

// UnknownTerminalError is returned by NegotiateTelnet when the client
// reported a terminal type that is not a 5250 display. It matches
// ErrUnknownTerminal with errors.Is.
type UnknownTerminalError struct {
	Type string // the TERMINAL-TYPE the client sent, upper-cased
}

func (e *UnknownTerminalError) Error() string {
	return fmt.Sprintf("%v: %q", ErrUnknownTerminal, e.Type)
}

// Unwrap lets errors.Is(err, ErrUnknownTerminal) work.
func (e *UnknownTerminalError) Unwrap() error { return ErrUnknownTerminal }

// lookupTerminal classifies a TERMINAL-TYPE string.
func lookupTerminal(termtype string) (termModel, error) {
	if m, ok := knownTerminals[termtype]; ok {
		return m, nil
	}
	// The form is IBM-<family>[-<model>].
	rest, ok := strings.CutPrefix(termtype, "IBM-")
	if !ok {
		return termModel{}, &UnknownTerminalError{Type: termtype}
	}
	family, _, _ := strings.Cut(rest, "-")
	color, ok := displayFamilies[family]
	if !ok {
		return termModel{}, &UnknownTerminalError{Type: termtype}
	}
	return termModel{24, 80, color, family == "5555"}, nil
}

// makeDeviceInfo builds the DevInfo from the terminal type and NEW-ENVIRON
// variables.
func makeDeviceInfo(termtype string, env map[string]string) (*deviceInfo,
	error) {

	m, err := lookupTerminal(termtype)
	if err != nil {
		return nil, err
	}
	d := &deviceInfo{
		rows:     m.rows,
		cols:     m.cols,
		termtype: termtype,
		env:      env,
		color:    m.color,
		dbcs:     m.dbcs,
	}

	// CODEPAGE is a CCSID in decimal, sometimes with leading zeros ("037").
	if v, ok := env["CODEPAGE"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			d.codepage = CodepageByCCSID(n)
		}
		if d.codepage == nil && tracing() {
			debug("unsupported CODEPAGE " + strconv.Quote(v))
		}
	}
	if d.codepage == nil && d.dbcs {
		d.codepage = CodepageByCCSID(defaultDBCSCodepage)
	}
	if d.codepage != nil && isDBCS(d.codepage) {
		d.dbcs = true
	}
	return d, nil
}
