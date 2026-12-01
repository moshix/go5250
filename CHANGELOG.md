# Changelog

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
