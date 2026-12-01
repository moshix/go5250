// Package codepage converts between UTF-8 and the EBCDIC code pages a 5250
// terminal displays, including the mixed SBCS/DBCS (SO/SI) pages used for
// Japanese, Korean and Chinese.
//
// Output from Encode is safe to drop straight into a 5250 data stream:
// outside SO..SI runs every byte is 0x40 or above, so text can never be
// mistaken for an order (SBA 0x11, etc.) or a field attribute (0x20-0x3F).
//
// Tables are generated from ICU .ucm files (see generate/) and are only
// unpacked the first time a page is used.
package codepage

import (
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"sync"
)

//go:generate go run ./generate -in ${UCMDIR} -out .

//go:embed tables/*.bin
var tableFS embed.FS

const (
	// SO and SI switch a mixed page into and out of double-byte mode.
	SO = 0x0E
	SI = 0x0F

	blank      = 0x40   // EBCDIC space
	dbcsBlank  = 0x4040 // EBCDIC ideographic space
	minDisplay = 0x40   // lowest byte that is a printable character
)

// pageInfo is a registry entry; pageList itself is generated (zz_pages.go).
type pageInfo struct {
	ccsid  int
	dbcs   bool
	file   string
	source string
}

// Codepage is one EBCDIC code page. The zero value is not usable; obtain
// pages from ByCCSID. A *Codepage is safe for concurrent use.
type Codepage struct {
	id    string
	ccsid int
	dbcs  bool
	file  string

	once sync.Once
	t    *tables
}

// tables is the unpacked form of a .bin file. It is read-only once built.
type tables struct {
	sbcsDec [256]rune // single byte -> rune, utf8.RuneError if unmapped

	// dbcsDec maps a double-byte code to a rune. It is indexed by
	// (lead-0x40)*dbcsSpan + (trail-0x40), which covers 0x4040-0xFFFF and
	// keeps the slice to 192*192 entries. nil on SBCS pages.
	dbcsDec []rune

	// enc maps a rune to its code; values below 0x100 are single-byte
	// codes, anything else is a double-byte code.
	enc map[rune]uint16

	sbcsSub byte   // page's own '?'
	dbcsSub uint16 // page's double-byte substitution
}

const dbcsSpan = 0x100 - 0x40

func dbcsIndex(code uint16) int {
	return int((code>>8)-0x40)*dbcsSpan + int((code&0xFF)-0x40)
}

var byCCSID = make(map[int]*Codepage, len(pageList))

func init() {
	for _, p := range pageList {
		byCCSID[p.ccsid] = &Codepage{
			id:    pageID(p.ccsid),
			ccsid: p.ccsid,
			dbcs:  p.dbcs,
			file:  p.file,
		}
	}
}

// pageID formats a CCSID the way the rest of the library names pages:
// three digits at least, so 37 becomes "037".
func pageID(ccsid int) string {
	return fmt.Sprintf("%03d", ccsid)
}

// ByCCSID returns the code page for ccsid, or nil if it is not supported.
// 37 is IBM CP037 exactly as ICU defines it ('[' 0xBA, ']' 0xBB,
// '¢' 0x4A, '!' 0x5A).
func ByCCSID(ccsid int) *Codepage {
	return byCCSID[ccsid]
}

// CCSIDs returns every supported CCSID in ascending order.
func CCSIDs() []int {
	ids := make([]int, 0, len(byCCSID))
	for id := range byCCSID {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// ID returns the page name, e.g. "037", "1047" or "930".
func (c *Codepage) ID() string { return c.id }

// CCSID returns the IBM coded character set identifier.
func (c *Codepage) CCSID() int { return c.ccsid }

// DBCS reports whether this is a mixed single/double-byte page that uses
// SO/SI shifts.
func (c *Codepage) DBCS() bool { return c.dbcs }

func (c *Codepage) String() string { return "CP" + c.id }

// load returns the page's tables, unpacking them on first use.
func (c *Codepage) load() *tables {
	c.once.Do(func() {
		data, err := tableFS.ReadFile("tables/" + c.file)
		if err != nil {
			panic("codepage: missing table " + c.file + ": " + err.Error())
		}
		t, err := parseTables(data)
		if err != nil {
			panic("codepage: corrupt table " + c.file + ": " + err.Error())
		}
		c.t = t
	})
	return c.t
}

var errTruncated = errors.New("truncated")

// parseTables unpacks the format written by generate/ (documented there).
func parseTables(data []byte) (*tables, error) {
	if len(data) < 9 || string(data[:4]) != "E5CP" {
		return nil, errors.New("bad magic")
	}
	if data[4] != 1 {
		return nil, fmt.Errorf("unsupported version %d", data[4])
	}
	isDBCS := data[5]&1 != 0
	t := &tables{
		sbcsSub: data[6],
		dbcsSub: binary.BigEndian.Uint16(data[7:9]),
		enc:     make(map[rune]uint16),
	}
	for i := range t.sbcsDec {
		t.sbcsDec[i] = 0xFFFD
	}
	if isDBCS {
		t.dbcsDec = make([]rune, dbcsSpan*dbcsSpan)
		for i := range t.dbcsDec {
			t.dbcsDec[i] = 0xFFFD
		}
	}
	rest := data[9:]

	// Sections in file order: round trip, decode only, encode only.
	for section := 0; section < 3; section++ {
		n, k := binary.Uvarint(rest)
		if k <= 0 {
			return nil, errTruncated
		}
		rest = rest[k:]
		var code uint64
		var r int64
		for i := uint64(0); i < n; i++ {
			dc, k1 := binary.Uvarint(rest)
			if k1 <= 0 {
				return nil, errTruncated
			}
			dr, k2 := binary.Varint(rest[k1:])
			if k2 <= 0 {
				return nil, errTruncated
			}
			rest = rest[k1+k2:]
			code += dc
			r += dr
			if code > 0xFFFF || r < 0 || r > 0x10FFFF {
				return nil, fmt.Errorf("entry out of range: %#x U+%X", code, r)
			}
			if section != 2 {
				if err := t.setDecode(uint16(code), rune(r)); err != nil {
					return nil, err
				}
			}
			if section != 1 {
				t.enc[rune(r)] = uint16(code)
			}
		}
	}
	if len(rest) != 0 {
		return nil, errors.New("trailing data")
	}
	return t, nil
}

func (t *tables) setDecode(code uint16, r rune) error {
	if code < 0x100 {
		t.sbcsDec[code] = r
		return nil
	}
	if t.dbcsDec == nil || code>>8 < 0x40 || code&0xFF < 0x40 {
		return fmt.Errorf("unexpected double-byte code %#x", code)
	}
	t.dbcsDec[dbcsIndex(code)] = r
	return nil
}
