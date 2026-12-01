package codepage

import (
	"math"
	"unicode/utf8"
)

// isControl reports whether r is a C0 or C1 control (or DEL). These never
// reach the screen as characters; they are shown as blanks.
func isControl(r rune) bool {
	return r < 0x20 || (r >= 0x7F && r <= 0x9F)
}

// lookup returns the code for r and whether it is a double-byte code,
// after applying the 5250 display rules:
//
//   - controls, and anything whose single-byte code is below 0x40 (orders
//     and attributes), become a blank;
//   - an unmappable rune becomes the page's '?', except on mixed pages
//     where a wide (East Asian) rune becomes the DBCS substitution so the
//     column layout of CJK text is preserved.
func (t *tables) lookup(r rune, mixed bool) (code uint16, double bool) {
	if isControl(r) {
		return blank, false
	}
	c, ok := t.enc[r]
	switch {
	case !ok:
		if mixed && isWide(r) {
			return t.dbcsSub, true
		}
		return uint16(t.sbcsSub), false
	case c < 0x100:
		if c < minDisplay {
			return blank, false
		}
		return c, false
	default:
		return c, true
	}
}

// Encode converts UTF-8 to EBCDIC for display on a 5250 screen.
//
// Outside SO..SI runs every output byte is 0x40-0xFF: control characters,
// and runes the page would place on an order or attribute byte, become
// 0x40 (blank). Unmappable runes become the page's own '?' (never 0x3F,
// which is an attribute byte). On mixed pages each run of double-byte
// characters is wrapped in SO/SI, and unmappable wide characters become
// the page's DBCS substitution inside the run. 0x11 (SBA) is never
// produced. Invalid UTF-8 bytes are treated as unmappable.
func (c *Codepage) Encode(s string) []byte {
	b, _ := c.EncodeCells(s, math.MaxInt)
	return b
}

// Cells reports how many screen cells Encode(s) occupies. On a 5250 every
// byte is one cell: SO and SI take one each, a DBCS character two.
func (c *Codepage) Cells(s string) int {
	_, n := c.EncodeCells(s, math.MaxInt)
	return n
}

// EncodeCells encodes s, truncated so that the result occupies at most n
// screen cells. It never splits a double-byte character and always closes
// an open SO with an SI inside the budget. It returns the encoded bytes
// and the number of cells they use (which equals len of the bytes).
func (c *Codepage) EncodeCells(s string, n int) ([]byte, int) {
	if n <= 0 {
		return nil, 0
	}
	t := c.load()
	out := make([]byte, 0, min(len(s)+2, n))

	// inDBCS tracks whether an SO is open. While it is, one cell of the
	// budget is implicitly reserved for the closing SI, so every check
	// below makes sure that cell stays free.
	inDBCS := false
	for _, r := range s {
		// Ranging over a string yields utf8.RuneError for invalid bytes,
		// which is not in any table and so becomes the substitution.
		code, double := t.lookup(r, c.dbcs)
		if double {
			need := 2
			if !inDBCS {
				need++ // SO
			}
			if len(out)+need+1 > n { // +1 keeps room for SI
				break
			}
			if !inDBCS {
				out = append(out, SO)
				inDBCS = true
			}
			out = append(out, byte(code>>8), byte(code))
			continue
		}
		need := 1
		if inDBCS {
			need++ // SI before the single-byte character
		}
		if len(out)+need > n {
			break
		}
		if inDBCS {
			out = append(out, SI)
			inDBCS = false
		}
		out = append(out, byte(code))
	}
	if inDBCS {
		out = append(out, SI)
	}
	return out, len(out)
}

// Decode converts EBCDIC from the terminal to UTF-8.
//
// Bytes below 0x40 (nulls, orders, attributes) become spaces, as do bytes
// that decode to a control character. On mixed pages SO/SI switch between
// single- and double-byte mode and are dropped from the output; an
// unterminated SO simply runs to the end of b. Unknown codes become
// U+FFFD.
func (c *Codepage) Decode(b []byte) string {
	t := c.load()
	out := make([]rune, 0, len(b))
	inDBCS := false
	for i := 0; i < len(b); i++ {
		x := b[i]
		if c.dbcs && (x == SO || x == SI) {
			inDBCS = x == SO
			continue
		}
		if x < minDisplay {
			// Inside a DBCS run this also catches stray nulls the
			// terminal may pad a field with; each is one cell.
			out = append(out, ' ')
			continue
		}
		if !inDBCS {
			out = append(out, printable(t.sbcsDec[x]))
			continue
		}
		// A double-byte character needs a trail byte; a missing or
		// invalid one consumes only the lead byte.
		if i+1 >= len(b) || b[i+1] < minDisplay {
			out = append(out, utf8.RuneError)
			continue
		}
		code := uint16(x)<<8 | uint16(b[i+1])
		i++
		out = append(out, printable(t.dbcsDec[dbcsIndex(code)]))
	}
	return string(out)
}

func printable(r rune) rune {
	if isControl(r) {
		return ' '
	}
	return r
}
