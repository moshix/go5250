// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// Rules maps field names to their validation rules. Fields without an
// entry are not validated.
type Rules map[string]FieldRules

// Validator checks a field value and returns true if it is acceptable.
type Validator func(input string) bool

// NonBlank accepts any value that isn't empty after trimming blanks.
var NonBlank Validator = func(input string) bool {
	return strings.TrimSpace(input) != ""
}

var isIntegerRegexp = regexp.MustCompile(`^-?[0-9]+$`)

// IsInteger accepts an optionally negative whole number, blanks around it
// allowed.
var IsInteger Validator = func(input string) bool {
	return isIntegerRegexp.MatchString(strings.TrimSpace(input))
}

// FieldRules are the validation rules for one field.
type FieldRules struct {
	// MustChange requires the operator to change the field from its
	// initial value: the entry in the values map if there is one, else the
	// field's Content. On a field that starts empty this makes it
	// required.
	MustChange bool

	// ErrorText is shown in the error field when MustChange or Validator
	// fails. When empty, a message naming the field is used.
	ErrorText string

	// Validator, if not nil, must accept the value. It runs after the
	// MustChange check.
	Validator Validator

	// Reset puts the field back to its Content whenever the screen is
	// shown, also after a failed validation or an unexpected key. As in
	// go3270 this is the field's Content, even when the values map passed
	// to HandleScreen had an override for it: Reset means "always show the
	// screen's own default here".
	Reset bool
}

// HandleScreen shows a screen and loops until the operator presses one of
// pfkeys with every rule satisfied, or one of exitkeys (returned without
// validation). Any other key, or a failed rule, shows the screen again
// with the operator's input kept and a message in the field named
// errorField. crow/ccol place the cursor. The optional codepage is used
// for all text (nil or absent: the global default).
//
// The screen is always 24x80; use HandleScreenAlt for the large screen.
func HandleScreen(screen Screen, rules Rules, values map[string]string,
	pfkeys, exitkeys []AID, errorField string, crow, ccol int,
	conn net.Conn, codepage ...Codepage) (Response, error) {

	return HandleScreenAlt(screen, rules, values, pfkeys, exitkeys,
		errorField, crow, ccol, conn, nil, codepage...)
}

// HandleScreenAlt is HandleScreen for the screen size selected by dev (see
// ScreenOpts.AltScreen); a nil dev means 24x80.
func HandleScreenAlt(screen Screen, rules Rules, values map[string]string,
	pfkeys, exitkeys []AID, errorField string, crow, ccol int,
	conn net.Conn, dev DevInfo, codepage ...Codepage) (Response, error) {

	var cp Codepage
	if len(codepage) > 0 {
		cp = codepage[0]
	}
	return HandleScreenOpts(screen, rules, values, pfkeys, exitkeys,
		errorField, conn, ScreenOpts{CursorRow: crow, CursorCol: ccol,
			AltScreen: dev, Codepage: cp})
}

// HandleScreenOpts is the general form of HandleScreen. opts supplies the
// screen size (AltScreen), the code page, the cursor position, the
// NoDataKeys and a PostSendCallback, which is called with CallbackData
// every time the screen is drawn, including each redraw after a failed
// validation. NoClear and NoResponse (and with them MoveCursor) are
// ignored: every round is a full screen that waits for a key.
//
// Exit keys return the field values like any other key, as in go3270.
// Keys in opts.NoDataKeys return without field data (empty Values); a
// pfkey among them returns at once without running the rules, since there
// is nothing to validate. The mask doesn't get a key past the display's
// own field checks, see ScreenOpts.NoDataKeys.
//
// PostSendCallback keeps go3270's signature, so it only receives
// CallbackData. To follow the loop's state, for example how many times
// the screen has been drawn, pass a closure that captures your own
// variables (CallbackData can stay nil). The callback runs after the
// screen is sent and before the key is read.
//
// opts.SendLock works across the rounds: the caller holds it when calling
// HandleScreenOpts, the first draw releases it, and every redraw takes it
// again with Lock and releases it once sent. So each screen is sent with
// the lock held, the lock is never held while waiting for a key, and it is
// not held when HandleScreenOpts returns, whatever it returns.
//
// Compared with go3270, rules are checked in screen order rather than in
// random map order, MustChange compares against the value the screen was
// actually shown with, a failing Validator shows the rule's ErrorText when
// it has one, and a rule without ErrorText still produces a message.
func HandleScreenOpts(screen Screen, rules Rules, values map[string]string,
	pfkeys, exitkeys []AID, errorField string, conn net.Conn,
	opts ScreenOpts) (Response, error) {

	dev := opts.AltScreen
	opts.NoClear, opts.NoResponse = false, false

	// The initial value of each named field is what the operator first
	// sees: the override from values if present, otherwise Content.
	initial := make(map[string]string)
	content := make(map[string]string) // Content of each named field
	var order []string                 // named fields in screen order
	for i := range screen {
		name := screen[i].Name
		if name == "" {
			continue
		}
		if _, seen := initial[name]; seen {
			continue
		}
		content[name] = screen[i].Content
		if v, ok := values[name]; ok {
			initial[name] = v
		} else {
			initial[name] = screen[i].Content
		}
		order = append(order, name)
	}

	// Where the error field's text starts, for fitting the messages the
	// loop makes up itself.
	_, cols := screenDims(dev)
	errCol := -1
	errEnd := false // the error field gets an ending attribute after its text
	for i := range screen {
		if f := &screen[i]; f.Name == errorField {
			errCol = f.Col
			errEnd = !f.Write && !f.Bypass && !f.PositionOnly &&
				!f.AttributeOnly && fieldAttribute(f.Color,
				f.Highlighting, f.Intense, f.Hidden) != 0x20
			break
		}
	}

	// Work on a copy so the caller's map is left alone.
	myValues := make(map[string]string, len(values))
	for k, v := range values {
		myValues[k] = v
	}

	drawn := false // the first draw happened, SendLock was released
mainloop:
	for {
		for _, name := range order {
			if rules[name].Reset {
				myValues[name] = content[name]
			}
		}

		// The caller holds SendLock for the first draw. A redraw takes it
		// again; ShowScreenOpts releases it after every send.
		if drawn && opts.SendLock != nil {
			opts.SendLock.Lock()
		}
		drawn = true
		resp, err := ShowScreenOpts(screen, myValues, conn, opts)
		if err != nil {
			return resp, err
		}

		if aidInArray(resp.AID, exitkeys) {
			return resp, nil
		}

		// A key in NoDataKeys came without field data, like Clear or
		// Help: its (empty) values must not replace the operator's input,
		// and there is nothing to validate.
		noData := noDataAID(resp.AID) || aidInArray(resp.AID,
			opts.NoDataKeys)

		if !aidInArray(resp.AID, pfkeys) {
			if !noData {
				myValues = mergeFieldValues(myValues, resp.Values)
			}
			myValues[errorField] = fitMessage(AIDtoString(resp.AID)+
				": unknown key", errCol, cols, errEnd)
			continue
		}

		// An accepted key that carries no data can't be validated, so it
		// returns at once, rules or not. That includes pfkeys listed in
		// opts.NoDataKeys.
		if noData {
			return resp, nil
		}

		myValues = mergeFieldValues(myValues, resp.Values)
		delete(myValues, errorField) // errors don't survive a resubmit

		for _, name := range order {
			rule, ok := rules[name]
			if !ok {
				continue
			}
			value, ok := myValues[name]
			if !ok {
				continue // e.g. a protected field with no value
			}
			if rule.MustChange && value == initial[name] {
				myValues[errorField] = errorText(rule, fitMessage(
					fmt.Sprintf("Please enter a valid value for %s.", name),
					errCol, cols, errEnd))
				continue mainloop
			}
			if rule.Validator != nil && !rule.Validator(value) {
				myValues[errorField] = errorText(rule, fitMessage(
					fmt.Sprintf("Value for %s is not valid", name),
					errCol, cols, errEnd))
				continue mainloop
			}
		}
		return resp, nil
	}
}

// fitMessage shortens a message HandleScreen generated (they contain field
// names of any length) so that, written in the error field whose attribute
// is in column errCol, it ends by column 78 of an 80 column screen and the
// last column stays free. Text starts one column after the attribute. A
// coloured or highlighted field (endAttr) also gets a normal attribute
// right after its text, which must not land in column 79 either, so its
// text ends by column 77. Messages for wider screens and unknown error
// fields are left alone.
func fitMessage(msg string, errCol, cols int, endAttr bool) string {
	if cols != 80 || errCol < 0 {
		return msg
	}
	room := 78 - errCol // columns errCol+1 .. 78
	if endAttr {
		room-- // columns errCol+1 .. 77, ending attribute in 78
	}
	if room <= 0 {
		return ""
	}
	if r := []rune(msg); len(r) > room {
		return string(r[:room])
	}
	return msg
}

// errorText returns the rule's ErrorText, or fallback if it has none.
func errorText(rule FieldRules, fallback string) string {
	if rule.ErrorText != "" {
		return rule.ErrorText
	}
	return fallback
}

func aidInArray(aid AID, aids []AID) bool {
	for _, a := range aids {
		if a == aid {
			return true
		}
	}
	return false
}

// mergeFieldValues returns current plus every key of original that current
// doesn't have. Values of protected fields set by the caller don't come
// back from the terminal, so they have to be carried over this way.
func mergeFieldValues(original, current map[string]string) map[string]string {
	result := make(map[string]string, len(original)+len(current))
	for k, v := range current {
		result[k] = v
	}
	for k, v := range original {
		if _, ok := result[k]; !ok {
			result[k] = v
		}
	}
	return result
}
