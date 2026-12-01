// This file is part of https://github.com/moshix/go5250/

package go5250

// Color is a field colour. The names and values are the same as go3270's,
// so screens written for go3270 compile unchanged.
//
// A 5250 screen attribute is one byte, 001xxxxx, occupying one screen cell.
// The low five bits are, on a monochrome display:
//
//	0x10 column separator
//	0x08 blink
//	0x04 underscore
//	0x02 high intensity
//	0x01 reverse image
//	0x07 (all three) non-display
//
// Colour displays reuse the same 32 values to pick a colour, so there is no
// independent colour and highlight: each colour exists only with some
// highlights. The full set is
//
//	20 green        28 red             30 turquoise cs     38 pink
//	21 green rev    29 red rev         31 turquoise cs rev 39 pink rev
//	22 white        2A red blink       32 yellow cs        3A blue
//	23 white rev    2B red blink rev   33 yellow cs rev    3B blue rev
//	24 green ul     2C red ul          34 turquoise cs ul  3C pink ul
//	25 green ul rev 2D red ul rev      35 turq cs ul rev   3D pink ul rev
//	26 white ul     2E red ul blink    36 yellow cs ul     3E blue ul
//	27 non-display  2F red non-display 37 non-display      3F non-display
//
// (cs = column separator, ul = underscore, rev = reverse image.)
//
// A field's Color, Highlighting, Intense and Hidden settings map to the
// nearest of those:
//
//	colour           plain  Reverse  Underscore  Blink  ColumnSep  Hidden
//	Default, Green   20     21       24          (1)    (2)        27
//	  + Intense      22     23       26          (1)    (2)        27
//	White            22     23       26          23     22         27
//	Red              28     29       2C          2A     28         2F
//	Turquoise        30     31       34          31     30         37
//	Yellow           32     33       36          33     32         37
//	Pink             38     39       3C          39     38         3F
//	Blue             3A     3B       3E          3B     3A         3F
//
//	(1) DefaultColor: 2A, red blink. Green: 21/23, reverse.
//	(2) DefaultColor: 30 (32 when Intense). Green: 20/22, no separator.
//
// The rules behind the table:
//   - Intense has no bit of its own on colour displays. It turns default or
//     green text white (high intensity on monochrome) and is ignored for
//     the other colours, which already are their own brightness.
//   - Blink only exists in red. A field without a colour gets red blink,
//     which blinks (with high intensity) on monochrome displays too. An
//     explicit colour is kept and gets reverse image instead, the closest
//     emphasis that colour has.
//   - Column separators only exist in the turquoise and yellow group. A
//     field without a colour moves into it (turquoise, or yellow when
//     Intense), which on monochrome is exactly "column separator" (plus
//     high intensity). Turquoise and yellow always have separators; for
//     the other colours the request is ignored.
//   - Hidden wins over everything and picks the non-display value of the
//     colour's group.
//
// Monochrome displays read the same bytes as bits, so the defaults stay
// meaningful there: green/default is normal, white is bright, underscore
// and reverse are themselves. Note that on monochrome red (0x28) means
// blink and pink/blue include blink and column separators: that is how
// IBM laid out the colours, not something a host can change.
type Color byte

// The field colours.
const (
	DefaultColor Color = 0
	Blue         Color = 0xf1
	Red          Color = 0xf2
	Pink         Color = 0xf3
	Green        Color = 0xf4
	Turquoise    Color = 0xf5
	Yellow       Color = 0xf6
	White        Color = 0xf7
)

// Highlight is a field highlighting mode. Only one applies per field.
type Highlight byte

// The highlighting modes. ColumnSeparator is a 5250 addition: vertical
// dots between the characters of the field.
const (
	DefaultHighlight Highlight = 0
	Blink            Highlight = 0xf1
	ReverseVideo     Highlight = 0xf2
	Underscore       Highlight = 0xf4
	ColumnSeparator  Highlight = 0xf8
)

// fieldAttribute maps the go3270 style settings to a 5250 attribute byte;
// see the Color documentation for the table and the rules behind it.
func fieldAttribute(c Color, h Highlight, intense, hidden bool) byte {
	// Each colour group: plain, reverse, underscore and non-display bytes.
	type group struct{ plain, rev, ul, nd byte }
	var g group
	switch c {
	case Red:
		g = group{0x28, 0x29, 0x2c, 0x2f}
	case Turquoise:
		g = group{0x30, 0x31, 0x34, 0x37}
	case Yellow:
		g = group{0x32, 0x33, 0x36, 0x37}
	case Pink:
		g = group{0x38, 0x39, 0x3c, 0x3f}
	case Blue:
		g = group{0x3a, 0x3b, 0x3e, 0x3f}
	case White:
		g = group{0x22, 0x23, 0x26, 0x27}
	default: // DefaultColor, Green and anything unknown
		if intense {
			g = group{0x22, 0x23, 0x26, 0x27}
		} else {
			g = group{0x20, 0x21, 0x24, 0x27}
		}
	}
	noColor := c != Red && c != Turquoise && c != Yellow && c != Pink &&
		c != Blue && c != White && c != Green

	if hidden {
		return g.nd
	}
	switch h {
	case ReverseVideo:
		return g.rev
	case Underscore:
		return g.ul
	case Blink:
		if c == Red || noColor {
			return 0x2a
		}
		return g.rev
	case ColumnSeparator:
		if noColor {
			if intense {
				return 0x32
			}
			return 0x30
		}
		return g.plain
	}
	return g.plain
}
