# Changelog

## Unreleased

Suggested version: 0.3.0 (new API, nothing removed or changed). `Version`
still says 0.2.0 until the release is tagged.

- `Field.Bypass`: a protected input field. It is sent as an SF with the
  bypass bit and without the MDT bit in its field format word, so the
  operator can't key into it (operator error 0005), Field Advance skips
  it and it is never in `Response.Values`. Write is implied; it takes
  `Length`, `Content`, the values map and the usual colour and
  highlighting. `Mandatory` or `MandatoryFill` on a bypass field is an
  error.
- `ScreenOpts.MoveCursor`: a `NoClear` update can place the cursor at
  `CursorRow`/`CursorCol` while a read is pending. It is sent as a Write
  To Display with CC1 0x20 (lock only), an Insert Cursor order and CC2
  0x08 (unlock). Typed input, MDTs and the pending Read MDT Fields are
  kept.
- `ScreenOpts.SendLock`: a `sync.Locker` the caller holds when calling
  `ShowScreenOpts`, unlocked exactly once on every path: right after the
  screen is written and before waiting for the response, or before
  returning a build or write error. `HandleScreenOpts` locks it again
  before each redraw. `PostSendCallback` still works as before.
- example3 releases its paint lock with `SendLock` instead of a
  `PostSendCallback`.
- The internal fake terminal refuses data keys in bypass fields with
  error 0005 (`ErrProtected`) and has a `FieldAdvance` key.

## 0.2.0

- Added the `Version` constant and this changelog. The library code is
  the same as in 0.1.0.

Features in this release:

- TN5250 negotiation (RFC 1205, RFC 2877), including NEW-ENVIRON
  variables, device name and code page; only 5250 display terminal types
  are accepted.
- Screens and fields with the go3270 API: `ShowScreenOpts`,
  `HandleScreen`, `HandleScreenAlt`, `HandleScreenOpts` and
  `RunTransactions`.
- 5250 field options: `Length`, `Mandatory`, `MandatoryFill`,
  `RightAdjust`, `ZeroFill`, `Uppercase`, `FieldExit`, `AutoEnter`,
  `Dup`, `Signed`, `DigitsOnly` and `DBCS`.
- Partial screen updates (`NoClear`, `NoResponse`) that leave typed
  input, the cursor and a pending read alone.
- `ScreenOpts.NoDataKeys` for function keys that return without field
  data.
- 24x80 and 27x132 screens.
- 41 EBCDIC code pages, CP037 by default, including mixed SBCS/DBCS
  pages for Japanese, Korean and Chinese.
- `ReadImmediate`, `WaitResponse`, `ReadScreen`, `SaveScreen`,
  `RestoreScreen`, `WriteErrorLine`, `SetMessageLight` and `SoundAlarm`.
- Four examples: connection handling, field formats and colours, a chat
  with selective updates, and a `RunTransactions` application.

## 0.1.0

Initial commit (not tagged).
