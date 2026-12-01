// This file is part of https://github.com/moshix/go5250/

package go5250

import "github.com/moshix/go5250/internal/codepage"

// Codepage translates between UTF-8 and the EBCDIC code page the terminal
// uses. The library's own code pages (Codepage037 and friends) also know
// how many screen cells a string occupies, which matters for DBCS pages
// where a double-byte character takes two cells and the SO/SI shift bytes
// take one each.
//
// You can supply your own implementation. A custom Codepage is treated as
// single-byte: one encoded byte per screen cell. Encode must never return
// bytes below 0x40 (they are 5250 orders and attributes), and in particular
// never 0x11.
type Codepage interface {
	// Decode converts EBCDIC bytes from the terminal into a UTF-8 string.
	Decode(e []byte) string

	// Encode converts a UTF-8 string into EBCDIC bytes.
	Encode(s string) []byte

	// ID returns the name of the code page, usually the CCSID as a
	// number such as "037" or "273".
	ID() string
}

// cellCoder is implemented by the library's code pages. It lets screen
// layout truncate text to a field without splitting a DBCS character.
type cellCoder interface {
	EncodeCells(s string, n int) ([]byte, int)
	Cells(s string) int
}

// dbcsReporter is implemented by the library's code pages.
type dbcsReporter interface {
	DBCS() bool
}

// IsDBCS reports whether cp is a mixed single/double-byte code page (930,
// 939, 1390, 1399, 933, 1364, 935, 1388, 937, 1371). A nil cp means the
// global default. A custom Codepage counts as DBCS only if it has a method
//
//	DBCS() bool
//
// returning true; the library then also lets screen layout give its input
// fields the ideographic field type (see Field.DBCS). Without that method a
// custom page is single-byte.
//
// A custom DBCS page should also implement
//
//	EncodeCells(s string, n int) ([]byte, int)
//	Cells(s string) int
//
// with the semantics of the built-in pages (truncate to n screen cells
// without splitting a double-byte character, closing an open SO with an
// SI within the budget). Without them the library falls back to cutting
// the output of Encode itself, keeping SO/SI and whole double-byte pairs,
// and counts one cell per encoded byte.
func IsDBCS(cp Codepage) bool { return isDBCS(cpOrDefault(cp)) }

// isDBCS reports whether cp is a mixed SBCS/DBCS code page.
func isDBCS(cp Codepage) bool {
	d, ok := cp.(dbcsReporter)
	return ok && d.DBCS()
}

// encodeCells encodes s with cp, limited to n screen cells, and returns the
// bytes and the cells used.
//
// The library's own code pages are DBCS aware and already guarantee that
// they never emit bytes below 0x40 other than SO/SI, so their EncodeCells is
// used as is. For any other Codepage the output of Encode is cut to n bytes
// (one byte per cell) and every byte below 0x40 is replaced by a blank,
// since such a byte would be taken for an order or an attribute. A custom
// page that reports DBCS keeps its SO (0x0E) and SI (0x0F) bytes and is cut
// by truncateMixed instead. Either way the result is a copy, because Encode
// may return a slice the code page keeps using.
func encodeCells(cp Codepage, s string, n int) ([]byte, int) {
	if n <= 0 {
		return nil, 0
	}
	if cc, ok := cp.(cellCoder); ok {
		return cc.EncodeCells(s, n)
	}
	enc := cp.Encode(s)
	if isDBCS(cp) {
		b := truncateMixed(enc, n)
		return b, len(b)
	}
	if len(enc) > n {
		enc = enc[:n]
	}
	b := make([]byte, len(enc))
	for i, c := range enc {
		if c < 0x40 {
			c = 0x40
		}
		b[i] = c
	}
	return b, len(b)
}

// Shift bytes of mixed SBCS/DBCS text.
const (
	shiftOut = 0x0e // start of a double-byte run
	shiftIn  = 0x0f // back to single-byte
)

// truncateMixed cuts mixed SBCS/DBCS bytes to at most n cells (one per
// byte). It never splits a double-byte pair and, if the cut falls inside a
// double-byte run, ends that run with an SI that still fits in n. Other
// bytes below 0x40 become blanks, as for single-byte pages.
func truncateMixed(enc []byte, n int) []byte {
	out := make([]byte, 0, min(len(enc)+1, n))
	inDBCS := false
	for i := 0; i < len(enc); {
		c := enc[i]
		switch {
		case c == shiftOut:
			// SO + one pair + SI must fit, or the run is dropped.
			if !inDBCS {
				if len(out)+4 > n {
					return out
				}
				out = append(out, shiftOut)
				inDBCS = true
			}
			i++
		case c == shiftIn:
			if inDBCS {
				out = append(out, shiftIn)
				inDBCS = false
			}
			i++
		case inDBCS:
			if i+1 >= len(enc) || len(out)+3 > n { // pair + closing SI
				out = append(out, shiftIn)
				return out
			}
			out = append(out, enc[i], enc[i+1])
			i += 2
		default:
			if len(out)+1 > n {
				return out
			}
			if c < 0x40 {
				c = 0x40
			}
			out = append(out, c)
			i++
		}
	}
	if inDBCS {
		out = append(out, shiftIn)
	}
	return out
}

// Cells returns how many screen cells s takes when encoded with cp (nil
// means the global default). For the library's DBCS code pages a
// double-byte character counts two cells and every SO/SI shift one; for
// single-byte and custom code pages it is the length of the encoded text.
// Use it to line up text on the screen.
func Cells(cp Codepage, s string) int {
	cp = cpOrDefault(cp)
	if cc, ok := cp.(cellCoder); ok {
		return cc.Cells(s)
	}
	return len(cp.Encode(s))
}

// defaultCodepage is used whenever a nil Codepage is passed. CP037 is what
// IBM i systems in the US and most TN5250 clients use out of the box.
var defaultCodepage Codepage = Codepage037()

// SetCodepage sets the global default code page, used whenever a call
// gets a nil Codepage (and by the deprecated ShowScreen functions). It is
// not synchronised: call it during program start-up. For per-client code
// pages, pass DevInfo.Codepage() in ScreenOpts.Codepage instead.
func SetCodepage(cp Codepage) {
	if cp != nil {
		defaultCodepage = cp
	}
}

// cpOrDefault returns cp, or the global default when cp is nil.
func cpOrDefault(cp Codepage) Codepage {
	if cp == nil {
		return defaultCodepage
	}
	return cp
}

// CodepageByCCSID returns the code page for an IBM CCSID (37, 273, 1140,
// 930, ...), or nil if the library doesn't have it.
func CodepageByCCSID(ccsid int) Codepage {
	c := codepage.ByCCSID(ccsid)
	if c == nil {
		// Return an untyped nil, not a nil *Codepage wrapped in an
		// interface, so callers can compare with nil.
		return nil
	}
	return c
}

// SupportedCCSIDs lists every CCSID CodepageByCCSID accepts.
func SupportedCCSIDs() []int { return codepage.CCSIDs() }

// Single byte code pages.

func Codepage037() Codepage  { return CodepageByCCSID(37) }
func Codepage273() Codepage  { return CodepageByCCSID(273) }
func Codepage277() Codepage  { return CodepageByCCSID(277) }
func Codepage278() Codepage  { return CodepageByCCSID(278) }
func Codepage280() Codepage  { return CodepageByCCSID(280) }
func Codepage284() Codepage  { return CodepageByCCSID(284) }
func Codepage285() Codepage  { return CodepageByCCSID(285) }
func Codepage297() Codepage  { return CodepageByCCSID(297) }
func Codepage420() Codepage  { return CodepageByCCSID(420) }
func Codepage424() Codepage  { return CodepageByCCSID(424) }
func Codepage500() Codepage  { return CodepageByCCSID(500) }
func Codepage870() Codepage  { return CodepageByCCSID(870) }
func Codepage871() Codepage  { return CodepageByCCSID(871) }
func Codepage875() Codepage  { return CodepageByCCSID(875) }
func Codepage880() Codepage  { return CodepageByCCSID(880) }
func Codepage1025() Codepage { return CodepageByCCSID(1025) }
func Codepage1026() Codepage { return CodepageByCCSID(1026) }
func Codepage1047() Codepage { return CodepageByCCSID(1047) }
func Codepage1140() Codepage { return CodepageByCCSID(1140) }
func Codepage1141() Codepage { return CodepageByCCSID(1141) }
func Codepage1142() Codepage { return CodepageByCCSID(1142) }
func Codepage1143() Codepage { return CodepageByCCSID(1143) }
func Codepage1144() Codepage { return CodepageByCCSID(1144) }
func Codepage1145() Codepage { return CodepageByCCSID(1145) }
func Codepage1146() Codepage { return CodepageByCCSID(1146) }
func Codepage1147() Codepage { return CodepageByCCSID(1147) }
func Codepage1148() Codepage { return CodepageByCCSID(1148) }
func Codepage1149() Codepage { return CodepageByCCSID(1149) }
func Codepage1153() Codepage { return CodepageByCCSID(1153) }
func Codepage1154() Codepage { return CodepageByCCSID(1154) }
func Codepage1160() Codepage { return CodepageByCCSID(1160) }

// Mixed single/double byte (DBCS) code pages. Text is shifted into DBCS
// with SO (0x0E) and back with SI (0x0F); field lengths count screen cells.

func Codepage930() Codepage  { return CodepageByCCSID(930) }  // Japanese Katakana
func Codepage939() Codepage  { return CodepageByCCSID(939) }  // Japanese Latin
func Codepage1390() Codepage { return CodepageByCCSID(1390) } // Japanese Katakana, euro
func Codepage1399() Codepage { return CodepageByCCSID(1399) } // Japanese Latin, euro
func Codepage933() Codepage  { return CodepageByCCSID(933) }  // Korean
func Codepage1364() Codepage { return CodepageByCCSID(1364) } // Korean, euro
func Codepage935() Codepage  { return CodepageByCCSID(935) }  // Simplified Chinese
func Codepage1388() Codepage { return CodepageByCCSID(1388) } // Simplified Chinese, GBK
func Codepage937() Codepage  { return CodepageByCCSID(937) }  // Traditional Chinese
func Codepage1371() Codepage { return CodepageByCCSID(1371) } // Traditional Chinese, euro
