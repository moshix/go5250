package main

import (
	"strings"
	"testing"
)

const sample = `# comment
<code_set_name>  "test"
<uconv_class>    "EBCDIC_STATEFUL"
<subchar>        \xFE\xFE
<subchar1>       \x3F
CHARMAP
<U0041> \xC1 |0
<U003F> \x6F |0
<U000E> \x3F |2
<U00A6> \x6A |1
<U4E00> \x4C\x41 |0
<U4E01> \x4C\x42 |3
<U00E6><U0300> \xEC\xC3 |0
<U9999> \x30\x41 |0
<U3000> \x40\x40
END CHARMAP
`

func TestParseUCM(t *testing.T) {
	m, err := parseUCM(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	if !m.dbcs {
		t.Error("expected EBCDIC_STATEFUL to set dbcs")
	}
	if string(m.subchar) != "\xFE\xFE" {
		t.Errorf("subchar = %x", m.subchar)
	}
	want := []entry{{0xC1, 'A'}, {0x6F, '?'}, {0x4C41, 0x4E00}, {0x4040, 0x3000}}
	if len(m.roundTrip) != len(want) {
		t.Fatalf("roundTrip = %v, want %v", m.roundTrip, want)
	}
	for i := range want {
		if m.roundTrip[i] != want[i] {
			t.Errorf("roundTrip[%d] = %v, want %v", i, m.roundTrip[i], want[i])
		}
	}
	if len(m.encodeOnly) != 1 || m.encodeOnly[0] != (entry{0x6A, 0xA6}) {
		t.Errorf("encodeOnly = %v", m.encodeOnly)
	}
	if len(m.decodeOnly) != 1 || m.decodeOnly[0] != (entry{0x4C42, 0x4E01}) {
		t.Errorf("decodeOnly = %v", m.decodeOnly)
	}
	// |2 line, the combining sequence and the out-of-range DBCS code.
	if m.skipped != 3 {
		t.Errorf("skipped = %d, want 3", m.skipped)
	}
	if got := m.sbcsSub(); got != 0x6F {
		t.Errorf("sbcsSub = %#x", got)
	}
}

func TestParseUCMRejectsConflicts(t *testing.T) {
	bad := "CHARMAP\n<U0041> \\xC1 |0\n<U0042> \\xC1 |3\nEND CHARMAP\n"
	if _, err := parseUCM(strings.NewReader(bad)); err == nil {
		t.Error("expected an error for a code decoding to two runes")
	}
}
