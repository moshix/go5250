package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// entry is one code <-> rune pair. code < 0x100 is a single-byte code,
// anything larger is a double-byte code (lead<<8 | trail).
type entry struct {
	code uint16
	r    rune
}

// mapping is the parsed content of one .ucm file, split by direction.
type mapping struct {
	dbcs    bool   // uconv_class EBCDIC_STATEFUL
	subchar []byte // <subchar> bytes as declared in the header

	roundTrip  []entry // |0: used for both encode and decode
	decodeOnly []entry // |3: EBCDIC -> Unicode only
	encodeOnly []entry // |1: Unicode -> EBCDIC fallbacks only
	skipped    int     // lines we deliberately ignore (|2, |4, sequences)
}

func parseFile(path string) (*mapping, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseUCM(f)
}

// parseUCM reads the header and CHARMAP section of a .ucm file.
//
// The precision indicator at the end of each mapping line decides which
// direction(s) it applies to:
//
//	|0  round trip
//	|1  fallback, Unicode -> codepage only (several runes may share a code)
//	|2  "subchar1" mapping; we have our own substitution rules, so skip it
//	|3  reverse fallback, codepage -> Unicode only
//	|4  "good one-way" mapping (rare); skipped
//
// Lines without an indicator are treated as round trip, matching ICU.
func parseUCM(r io.Reader) (*mapping, error) {
	m := &mapping{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	inMap := false
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !inMap {
			switch {
			case line == "CHARMAP":
				inMap = true
			case strings.HasPrefix(line, "<uconv_class>"):
				m.dbcs = strings.Contains(line, `"EBCDIC_STATEFUL"`)
			case strings.HasPrefix(line, "<subchar>"):
				b, err := parseBytes(strings.TrimSpace(strings.TrimPrefix(line, "<subchar>")))
				if err != nil {
					return nil, fmt.Errorf("line %d: subchar: %w", lineNo, err)
				}
				m.subchar = b
			}
			continue
		}
		if line == "END CHARMAP" {
			break
		}
		if err := m.addLine(line); err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !inMap {
		return nil, fmt.Errorf("no CHARMAP section")
	}
	return m, m.validate()
}

// addLine parses "<U0041> \xC1 |0" (or a two-byte "\x45\x41") into the
// matching section.
func (m *mapping) addLine(line string) error {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return fmt.Errorf("malformed mapping %q", line)
	}
	uni := fields[0]
	// Multi-code-point sequences such as <U00E6><U0300> (JIS X 0213
	// combining forms in 1390/1399) cannot be represented by a
	// per-rune encoder; leave them out.
	if strings.Count(uni, "<U") != 1 || !strings.HasPrefix(uni, "<U") || !strings.HasSuffix(uni, ">") {
		m.skipped++
		return nil
	}
	cp, err := strconv.ParseUint(uni[2:len(uni)-1], 16, 32)
	if err != nil || cp > 0x10FFFF {
		return fmt.Errorf("bad code point %q", uni)
	}
	bs, err := parseBytes(fields[1])
	if err != nil {
		return err
	}

	precision := "0"
	if len(fields) >= 3 && strings.HasPrefix(fields[2], "|") {
		precision = fields[2][1:]
	}

	var code uint16
	switch len(bs) {
	case 1:
		code = uint16(bs[0])
	case 2:
		// Only accept codes inside the 5250 DBCS range. Anything else
		// could put a control or attribute byte inside an SO/SI run.
		if !validDBCS(bs[0], bs[1]) {
			m.skipped++
			return nil
		}
		code = uint16(bs[0])<<8 | uint16(bs[1])
	default:
		m.skipped++
		return nil
	}

	e := entry{code: code, r: rune(cp)}
	switch precision {
	case "0":
		m.roundTrip = append(m.roundTrip, e)
	case "1":
		m.encodeOnly = append(m.encodeOnly, e)
	case "3":
		m.decodeOnly = append(m.decodeOnly, e)
	case "2", "4":
		m.skipped++
	default:
		return fmt.Errorf("unknown precision %q", fields[2])
	}
	return nil
}

// validDBCS reports whether lead/trail form a displayable host DBCS code:
// both bytes in 0x41-0xFE, or the double-byte space 0x4040.
func validDBCS(lead, trail byte) bool {
	if lead == 0x40 && trail == 0x40 {
		return true
	}
	return lead >= 0x41 && lead <= 0xFE && trail >= 0x41 && trail <= 0xFE
}

// parseBytes parses a run of \xNN escapes.
func parseBytes(s string) ([]byte, error) {
	var out []byte
	for len(s) > 0 {
		if len(s) < 4 || s[0] != '\\' || s[1] != 'x' {
			return nil, fmt.Errorf("bad byte sequence %q", s)
		}
		v, err := strconv.ParseUint(s[2:4], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("bad byte sequence %q", s)
		}
		out = append(out, byte(v))
		s = s[4:]
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty byte sequence")
	}
	return out, nil
}

// validate makes sure each direction is a function: a code decodes to at
// most one rune and a rune encodes to at most one code.
func (m *mapping) validate() error {
	dec := make(map[uint16]rune)
	for _, es := range [][]entry{m.roundTrip, m.decodeOnly} {
		for _, e := range es {
			if prev, ok := dec[e.code]; ok {
				return fmt.Errorf("code %#x decodes to both U+%04X and U+%04X", e.code, prev, e.r)
			}
			dec[e.code] = e.r
		}
	}
	enc := make(map[rune]uint16)
	for _, es := range [][]entry{m.roundTrip, m.encodeOnly} {
		for _, e := range es {
			if prev, ok := enc[e.r]; ok {
				return fmt.Errorf("U+%04X encodes to both %#x and %#x", e.r, prev, e.code)
			}
			enc[e.r] = e.code
		}
	}
	if m.dbcs && len(m.subchar) != 2 {
		return fmt.Errorf("mixed page without a two-byte <subchar>")
	}
	return nil
}

// sbcsSub picks the single-byte substitution: the page's own '?'. 0x3F
// (the ICU default) is a 5250 attribute byte, so it is never used.
func (m *mapping) sbcsSub() byte {
	for _, es := range [][]entry{m.roundTrip, m.encodeOnly} {
		for _, e := range es {
			if e.r == '?' && e.code >= 0x40 && e.code <= 0xFF {
				return byte(e.code)
			}
		}
	}
	return 0x6F
}

// encode serialises the mapping in the format described in main.go.
func (m *mapping) encode() ([]byte, error) {
	out := []byte("E5CP")
	var flags byte
	var dbcsSub uint16
	if m.dbcs {
		flags |= 1
		dbcsSub = uint16(m.subchar[0])<<8 | uint16(m.subchar[1])
	}
	out = append(out, 1, flags, m.sbcsSub())
	out = binary.BigEndian.AppendUint16(out, dbcsSub)
	for _, es := range [][]entry{m.roundTrip, m.decodeOnly, m.encodeOnly} {
		sorted := append([]entry(nil), es...)
		sortEntries(sorted)
		out = binary.AppendUvarint(out, uint64(len(sorted)))
		var prevCode uint16
		var prevRune rune
		for _, e := range sorted {
			out = binary.AppendUvarint(out, uint64(e.code-prevCode))
			out = binary.AppendVarint(out, int64(e.r-prevRune))
			prevCode, prevRune = e.code, e.r
		}
	}
	return out, nil
}
