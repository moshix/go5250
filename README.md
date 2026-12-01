Go 5250 Server Library
======================

[![PkgGoDev](https://pkg.go.dev/badge/github.com/moshix/go5250)](https://pkg.go.dev/github.com/moshix/go5250)

go5250 lets you write Go servers for TN5250 clients. You describe a screen
as a list of fields, the library turns it into a 5250 data stream, sends it
to the terminal and hands you back the key the operator pressed and the
contents of the input fields.

It speaks TN5250 as described in RFC 1205 and RFC 2877 and the 5250 data
stream from IBM's *5250 Information Display System Functions Reference
Manual* (GA21-9247). It has been tested with tn5250 and web5250.

The API is modelled on Matthew Wilson's excellent
[go3270](https://github.com/racingmars/go3270) library. If you have
written a go3270 application, go5250 will feel familiar: `NegotiateTelnet`,
`Screen`, `Field`, `ShowScreenOpts`, `HandleScreen` and `RunTransactions`
all mean the same thing here.

**Project status:** young. The data stream is tested against an in-process
5250 terminal model and against real TN5250 client code, but it hasn't seen
much production traffic yet. The API may still change before v1.0.

Installing
----------

```
go get github.com/moshix/go5250
```

Go 1.24 or newer. No dependencies outside the standard library.

A small example
---------------

```go
ln, _ := net.Listen("tcp", ":2300")
for {
	conn, _ := ln.Accept()
	go func() {
		defer conn.Close()
		dev, err := go5250.NegotiateTelnet(conn)
		if err != nil {
			return
		}
		screen := go5250.Screen{
			{Row: 1, Col: 30, Content: "Hello from go5250", Intense: true},
			{Row: 4, Col: 2, Content: "Your name:"},
			{Row: 4, Col: 13, Name: "name", Write: true, Length: 20,
				Highlighting: go5250.Underscore},
			{Row: 23, Col: 2, Content: "F3=Exit", Color: go5250.Blue},
		}
		resp, err := go5250.ShowScreenOpts(screen, nil, conn,
			go5250.ScreenOpts{CursorRow: 4, CursorCol: 14,
				Codepage: dev.Codepage(), AltScreen: dev})
		if err == nil && resp.AID == go5250.AIDEnter {
			fmt.Println("hello,", resp.Values["name"])
		}
		go5250.Forget(conn)
	}()
}
```

Rows and columns start at 0. `Row`/`Col` is the cell that holds the
field's attribute byte; the text starts one cell to the right.

Examples
--------

Each example is a complete server. They all listen on port 2300 by
default (`-port` changes it). Run them from the repository root with
`go run ./exampleN`, or `go run .` inside the directory. Most examples
are more than one file, so `go run main.go` won't build.

 * **example1** handles the connection itself: negotiation with a
   deadline, rejecting clients that aren't 5250 displays, a screen showing
   everything that was negotiated (terminal type, 24x80 or 27x132, code
   page, device name, NEW-ENVIRON variables), an idle timeout, the message
   light, the alarm, the error line and a clean shutdown on Ctrl-C.
 * **example2** shows every way a field can look and behave: all colours
   against all highlights, and one input field for each 5250 field option
   (numeric, signed, mandatory, right adjust, auto enter, ...). Useful to
   see what your own terminal makes of each attribute.
 * **example3** is a small multi-user chat. When someone posts, every other
   session's message area is redrawn from a background goroutine while
   that user may be in the middle of typing a line. Their half-typed text,
   the cursor and the pending read are left alone.
 * **example4** is a tiny order entry application built with
   `RunTransactions()`: sign-on, menu, a data entry screen with
   validation rules and a help screen that returns to wherever it was
   called from. This is the recommended way to structure a larger
   application.

Building an application
-----------------------

For anything beyond a couple of screens, use `RunTransactions()`. Each
screen is a transaction function:

```go
type Tx func(conn net.Conn, dev DevInfo, data any) (next Tx, newdata any, err error)
```

A transaction shows its screen, decides what to do with the answer and
returns the next transaction and whatever data that one needs. Returning a
nil transaction ends the session. `RunTransactions` also cleans up the
per-connection state when it returns.

`HandleScreen()` (and `HandleScreenAlt()` for wide screens) wraps the usual
"show, validate, show again with an error" loop. Give it the keys that
should be accepted, the keys that leave immediately and a set of `Rules`
(`NonBlank`, `IsInteger` or your own `Validator`, `MustChange`, `Reset`).
`HandleScreenOpts()` does the same but takes a `ScreenOpts`, so you can pass
the code page, wide screen, cursor position, a callback that runs after
every redraw, and keys that should return without field data.

Updating part of the screen
---------------------------

`ScreenOpts{NoClear: true, NoResponse: true}` sends only the fields you
give it, without clearing the screen and without waiting for an answer.
It's built as a plain Write To Display with no control bits and no input
field definitions, so the terminal changes those cells and nothing else.
The keyboard stays unlocked, the cursor doesn't move, whatever the
operator has typed stays where it is, and a read issued earlier by another
goroutine is still pending. example3 relies on this.

Writes to one connection are serialised, so a background goroutine can
update the screen while another one is blocked in `ShowScreenOpts`. Don't
redefine input fields from the background goroutine while that read is
pending; the waiting goroutine decodes the answer with the layout it sent.

Add `MoveCursor: true` (with `CursorRow`/`CursorCol`) to such an update
to move the cursor as well. The update then locks the keyboard with CC1
(which resets no MDTs), puts an Insert Cursor order after the fields and
unlocks with CC2, which is what moves the cursor. Typed input keeps its
MDT and the pending read stays, so the next Enter returns the half-typed
fields as usual. The lock is needed because the 5250 manual ignores an
unlock while the keyboard is already unlocked. tn5250 and web5250 move
the cursor on any unlock. On real hardware a keystroke made in the
instant the update is processed can be refused, because the keyboard is
locked for that moment.

To keep a background update from overtaking a full screen built from
older data, both writers use one lock. The waiting goroutine passes it as
`ScreenOpts.SendLock`:

```go
mu.Lock()
data := snapshot() // what the screen shows
resp, err := go5250.ShowScreenOpts(build(data), nil, conn,
	go5250.ScreenOpts{SendLock: &mu}) // unlocked as soon as it is sent
```

`ShowScreenOpts` calls `Unlock` exactly once: right after the screen is
written, before it waits for the key, or before it returns an error if
the screen couldn't be built or sent. `HandleScreenOpts` takes the lock
again for each redraw. `PostSendCallback` still works too, but
`SendLock` saves you the `sync.Once` and the error-path bookkeeping.

Field options
-------------

Besides the go3270 field options (`Write`, `Intense`, `Hidden`, `Color`,
`Highlighting`, `NumericOnly`, `KeepSpaces`, `AttributeOnly`,
`PositionOnly`), a field can use the 5250 field format word directly:
`Length`, `Mandatory`, `MandatoryFill`, `RightAdjust`, `ZeroFill`,
`Uppercase`, `FieldExit`, `AutoEnter`, `Dup`, `Signed`, `DigitsOnly`,
`DBCS` and `Bypass`.
The terminal enforces these itself, before the operator can send the
screen. Keys listed in `ScreenOpts.NoDataKeys` (F1 to F24) come back
with the cursor position only, without any field data, which is handy for
keys like F3 or F12 that leave the screen anyway. This only controls what
is sent: a display that checks mandatory fields still checks them for
these keys.

`Bypass` makes a protected input field: an input field definition with
the bypass bit set and no MDT. It looks like any input field (an
`Underscore` bypass field shows its line, `Hidden` hides its text), but
the operator can't type into it (the terminal shows error 0005) and
Field Advance skips it. It never comes back in `Response.Values`.
`Write` is implied. Because it is an input field definition, a later
`NoClear` screen can turn it into a normal `Write` field at the same
position, or the other way round.

A 5250 has one attribute byte per field and only 32 of them, so colour and
highlighting can't be combined freely.
Every `Color`/`Highlight`/`Intense`/`Hidden` combination maps to the
nearest attribute that exists; the `Color` documentation has the table.
On a monochrome display the same byte is shown as intensity, underline,
reverse and blink.

Screens that a 5250 would reject (overlapping input fields, too many of
them, a field past the end of the screen) make `ShowScreenOpts` return an
error instead of sending a bad data stream.

Screen sizes and terminal types
-------------------------------

go5250 supports the two 5250 screen sizes, 24x80 and 27x132. The size
comes from the terminal type the client announces. Pass the `DevInfo` from
`NegotiateTelnet` as `ScreenOpts.AltScreen` to use the wide screen on models
that have it (IBM-3477-FC, IBM-3477-FG, IBM-3180-2); without it, every
screen is 24x80.

Accepted terminal types are the 5250 display families: 5251, 5291, 5292,
3179, 3180, 3196, 3197, 3476, 3477, 3486, 3487, 3488 and 5555 (DBCS).
Printer sessions and anything else get `ErrUnknownTerminal`.

Code pages
----------

`NegotiateTelnet` reads the client's NEW-ENVIRON variables (RFC 2877). If
the client sends a `CODEPAGE` that go5250 knows, `DevInfo.Codepage()`
returns it; pass that as `ScreenOpts.Codepage`. Otherwise the global
default is used, which is CP037 unless you change it with `SetCodepage()`.

Single-byte code pages:
`Codepage037()`, `Codepage273()`, `Codepage277()`, `Codepage278()`,
`Codepage280()`, `Codepage284()`, `Codepage285()`, `Codepage297()`,
`Codepage420()`, `Codepage424()`, `Codepage500()`, `Codepage870()`,
`Codepage871()`, `Codepage875()`, `Codepage880()`, `Codepage1025()`,
`Codepage1026()`, `Codepage1047()`, `Codepage1140()` to `Codepage1149()`,
`Codepage1153()`, `Codepage1154()` and `Codepage1160()`.

Mixed single/double-byte code pages (SO/SI):
Japanese `Codepage930()`, `Codepage939()`, `Codepage1390()`,
`Codepage1399()`; Korean `Codepage933()`, `Codepage1364()`; Simplified
Chinese `Codepage935()`, `Codepage1388()`; Traditional Chinese
`Codepage937()`, `Codepage1371()`. A double-byte character takes two screen
cells and the SO/SI bytes one each; field lengths and truncation are done
in cells, and `Cells()` tells you how wide a string will be. `IsDBCS()`
tells you whether a code page is one of these. On a DBCS code page, input
fields are marked as ideographic fields so the terminal accepts
double-byte input; `Field.DBCS` picks the type (open, either or
double-byte only) when the default doesn't suit.

`CodepageByCCSID(n)` looks a code page up by number. The tables are
generated from the ICU mapping files; see `internal/codepage/generate`.

Other 5250 functions
--------------------

 * `ReadImmediate` reads the input fields without waiting for a key.
 * `WaitResponse` keeps waiting for the answer to a screen after a read
   deadline expired, without sending it again.
 * `ReadScreen`, `SaveScreen` and `RestoreScreen`.
 * `WriteErrorLine` puts a message on the error line (Write Error Code);
   the operator clears it with Reset.
 * `SetMessageLight` and `SoundAlarm`.
 * The System Request, Attention, Help (in an error state) and Test
   Request keys come back as `AIDSysReq`, `AIDAttn`, `AIDHelpError` and
   `AIDTestRequest`.
 * `Builder`, `SendRecord` and `ReadRecord` give access to the raw data
   stream when you need something the higher-level functions don't do.
 * Set `go5250.Debug` to an `io.Writer` to trace what is sent and received.

Coming from go3270
------------------

Most code ports by changing the import path. The things to look at:

 * There are no PA keys. F13 to F24 are the usual replacement.
 * The last row is the terminal's error line.
 * `AttributeOnly` takes up a screen cell on a 5250.
 * Code pages 275, 803 and 924 aren't provided, and there is no
   "bracket" code page. The default is CP037.
 * If you don't use `RunTransactions`, call `Forget(conn)` when a
   connection ends.

The package documentation has the full list.

License
-------

go5250 is released under the Moshix License (MSL) 1.1. See
[LICENSE.md](LICENSE.md).
