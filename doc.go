// This file is part of https://github.com/moshix/go5250/

// Package go5250 is the host side of a TN5250 connection: it lets a Go
// program serve screens to IBM 5250 display stations and emulators over
// telnet (RFC 1205, RFC 2877), using the 5250 data stream described in the
// IBM 5250 Information Display System Functions Reference Manual
// (GA21-9247).
//
// The API follows github.com/racingmars/go3270, so an application written
// for go3270 can be ported mostly by changing the import: NegotiateTelnet,
// Screen and Field, ShowScreenOpts, HandleScreen, RunTransactions and the
// code page functions have the same names and meaning.
//
// # Porting from go3270
//
// The differences that need attention:
//
//   - There are no PA keys on a 5250, so AIDPA1, AIDPA2 and AIDPA3 don't
//     exist. Use function keys instead (F13-F24 are common choices), or
//     AIDAttn / AIDSysReq, which the 5250 reports for its Attention and
//     System Request keys.
//   - AID values differ from go3270's. Compare with the constants only.
//     5250 adds AIDHelp, AIDRollUp/AIDRollDown (alias AIDPageDown/
//     AIDPageUp), AIDPrint, AIDRecordBackspace and the synthetic AIDs
//     AIDSysReq, AIDAttn, AIDHelpError and AIDTestRequest.
//   - Screens are 24x80, or 27x132 on wide models (ScreenOpts.AltScreen).
//     The last row doubles as the terminal's error line.
//   - Colours and highlights are not independent on a 5250; the Color
//     documentation has the table of what each combination becomes.
//   - AttributeOnly takes a screen cell (see Field.AttributeOnly).
//   - DevInfo.SupportsGE always returns false.
//   - The default code page is CP037. Codepage275, Codepage803 and
//     Codepage924 are not provided.
//   - Fields gain 5250 options: Length, Mandatory, MandatoryFill,
//     RightAdjust, ZeroFill, Uppercase, FieldExit, AutoEnter, Dup, Signed,
//     DigitsOnly, DBCS and Bypass (a protected input field, never in
//     Response.Values).
//   - With a DBCS code page, Write fields get an ideographic field control
//     word by default (DBCSOpen for alphanumeric fields), so the operator
//     can type double-byte text; set Field.DBCS to choose another type or
//     DBCSNone for none.
//   - Input field definitions that a 5250 would reject (overlapping fields,
//     too many, past the end of the screen) make ShowScreenOpts return an
//     error instead of sending them.
//   - The library keeps a little state per connection; call Forget when a
//     connection ends unless RunTransactions manages it.
//
// # Updating a screen while a read is pending
//
// One goroutine can wait in ShowScreenOpts while others send
// ScreenOpts{NoClear: true, NoResponse: true} updates: those change the
// screen cells and leave the keyboard, the cursor, typed input and the
// pending read alone. With MoveCursor set, such an update also moves the
// cursor to CursorRow/CursorCol and still keeps the typed input and the
// read. A lock shared by all writers keeps an update from overtaking a
// full screen built from older data: the caller locks it, builds the
// screen and passes it as ScreenOpts.SendLock, and ShowScreenOpts unlocks
// it exactly once, as soon as the screen is sent (or when it fails
// before), never while waiting. example3 shows the pattern.
package go5250
