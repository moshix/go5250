package codepage

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// allPages is every page the package offers.
func allPages(t *testing.T) []*Codepage {
	t.Helper()
	var out []*Codepage
	for _, id := range CCSIDs() {
		cp := ByCCSID(id)
		if cp == nil {
			t.Fatalf("ByCCSID(%d) = nil for a listed CCSID", id)
		}
		out = append(out, cp)
	}
	return out
}

func printableASCII() string {
	var b strings.Builder
	for r := rune(0x20); r < 0x7F; r++ {
		b.WriteRune(r)
	}
	return b.String()
}

func TestRegistry(t *testing.T) {
	want := []int{37, 273, 277, 278, 280, 284, 285, 297, 420, 424, 500, 870,
		871, 875, 880, 930, 933, 935, 937, 939, 1025, 1026, 1047, 1140, 1141,
		1142, 1143, 1144, 1145, 1146, 1147, 1148, 1149, 1153, 1154, 1160,
		1364, 1371, 1388, 1390, 1399}
	got := CCSIDs()
	if len(got) != len(want) {
		t.Fatalf("CCSIDs() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("CCSIDs() = %v, want %v", got, want)
		}
	}

	tests := []struct {
		cp    *Codepage
		id    string
		ccsid int
		dbcs  bool
	}{
		{ByCCSID(37), "037", 37, false},
		{ByCCSID(273), "273", 273, false},
		{ByCCSID(1047), "1047", 1047, false},
		{ByCCSID(930), "930", 930, true},
		{ByCCSID(1399), "1399", 1399, true},
	}
	for _, tt := range tests {
		if tt.cp.ID() != tt.id || tt.cp.CCSID() != tt.ccsid || tt.cp.DBCS() != tt.dbcs {
			t.Errorf("got (%q, %d, %v), want (%q, %d, %v)",
				tt.cp.ID(), tt.cp.CCSID(), tt.cp.DBCS(), tt.id, tt.ccsid, tt.dbcs)
		}
	}
	for _, id := range []int{0, 1, 38, 1208, 65535, -37} {
		if cp := ByCCSID(id); cp != nil {
			t.Errorf("ByCCSID(%d) = %v, want nil", id, cp)
		}
	}
}

// Every table must unpack cleanly.
func TestTablesLoad(t *testing.T) {
	for _, cp := range allPages(t) {
		tb := cp.load()
		if (tb.dbcsDec != nil) != cp.DBCS() {
			t.Errorf("%s: DBCS table presence does not match DBCS()", cp)
		}
		if tb.sbcsSub < 0x40 {
			t.Errorf("%s: substitution %#x is not displayable", cp, tb.sbcsSub)
		}
		if cp.DBCS() && tb.dbcsSub != 0xFEFE {
			t.Errorf("%s: DBCS substitution %#x, want 0xFEFE", cp, tb.dbcsSub)
		}
	}
}

// asciiGaps lists printable ASCII characters a page genuinely lacks. CP420
// (Arabic) has no brackets, braces, backslash, caret, grave or tilde.
var asciiGaps = map[int]string{
	420: "[\\]^`{}~",
}

func TestASCIIRoundTrip(t *testing.T) {
	for _, cp := range allPages(t) {
		s := printableASCII()
		for _, r := range asciiGaps[cp.CCSID()] {
			// Missing characters must come out as the page's '?'.
			if got := cp.Encode(string(r)); !bytes.Equal(got, []byte{0x6F}) {
				t.Errorf("%s: Encode(%q) = % X, want 6F", cp, r, got)
			}
			s = strings.ReplaceAll(s, string(r), "")
		}
		enc := cp.Encode(s)
		if cp.DBCS() {
			// Mixed pages keep ASCII in the single-byte half, so
			// there must be no shifts at all.
			if bytes.IndexByte(enc, SO) >= 0 {
				t.Errorf("%s: ASCII encoded with SO", cp)
			}
		}
		if len(enc) != len(s) {
			t.Errorf("%s: encoded %d bytes for %d chars", cp, len(enc), len(s))
			continue
		}
		if got := cp.Decode(enc); got != s {
			t.Errorf("%s: round trip\n got %q\nwant %q", cp, got, s)
		}
	}
}

func TestKnownCodePoints(t *testing.T) {
	tests := []struct {
		ccsid int
		r     rune
		b     byte
	}{
		{37, 'A', 0xC1}, {37, 'a', 0x81}, {37, '0', 0xF0}, {37, ' ', 0x40},
		{37, '@', 0x7C}, {37, '$', 0x5B}, {37, '?', 0x6F},
		{37, '[', 0xBA}, {37, ']', 0xBB}, {37, '¤', 0x9F}, {37, 'Ý', 0xAD},
		{37, '¢', 0x4A}, {37, '!', 0x5A}, {37, '{', 0xC0}, {37, '¨', 0xBD},
		{273, '@', 0xB5}, {273, '[', 0x63}, {273, ']', 0xFC}, {273, '{', 0x43},
		{500, '[', 0x4A}, {500, ']', 0x5A},
		{1047, '[', 0xAD}, {1047, ']', 0xBD}, {1047, '¤', 0x9F},
		{1140, '€', 0x9F}, {1140, '[', 0xBA},
		{1141, '€', 0x9F}, {1141, '@', 0xB5},
		{1148, '€', 0x9F},
		{930, 'A', 0xC1}, {930, 'a', 0x62}, {930, 'ｱ', 0x81},
		{939, 'a', 0x81}, {939, 'ｱ', 0x59},
		{1390, 'ｱ', 0x81}, {1399, 'a', 0x81},
	}
	for _, tt := range tests {
		cp := ByCCSID(tt.ccsid)
		if got := cp.Encode(string(tt.r)); !bytes.Equal(got, []byte{tt.b}) {
			t.Errorf("%s: Encode(%q) = % X, want %02X", cp, tt.r, got, tt.b)
		}
		if got := cp.Decode([]byte{tt.b}); got != string(tt.r) {
			t.Errorf("%s: Decode(%02X) = %q, want %q", cp, tt.b, got, tt.r)
		}
	}
}

// CP037 must match ICU ibm-37 exactly for the characters most often
// confused between EBCDIC pages: brackets at 0xBA/0xBB, '¢' at 0x4A and
// '!' at 0x5A, in both directions.
func TestCP037Brackets(t *testing.T) {
	cp := ByCCSID(37)
	if got := cp.Encode("[]¢!"); !bytes.Equal(got, []byte{0xBA, 0xBB, 0x4A, 0x5A}) {
		t.Errorf("Encode([]¢!) = % X, want BA BB 4A 5A", got)
	}
	if got := cp.Decode([]byte{0xBA, 0xBB, 0x4A, 0x5A}); got != "[]¢!" {
		t.Errorf("Decode(BA BB 4A 5A) = %q, want \"[]¢!\"", got)
	}
	// Fullwidth '！' is an ICU fallback to '!' (encode only).
	if got := cp.Encode("！"); !bytes.Equal(got, []byte{0x5A}) {
		t.Errorf("Encode(！) = % X, want 5A", got)
	}
}

// 1140 is 037 with '€' in place of '¤'; 037 has no euro sign at all.
func TestEuroDifferences(t *testing.T) {
	if got := ByCCSID(37).Encode("€"); !bytes.Equal(got, []byte{0x6F}) {
		t.Errorf("037 Encode(€) = % X, want 6F", got)
	}
	if got := ByCCSID(1140).Decode([]byte{0x9F}); got != "€" {
		t.Errorf("1140 Decode(9F) = %q", got)
	}
	if got := ByCCSID(37).Decode([]byte{0x9F}); got != "¤" {
		t.Errorf("037 Decode(9F) = %q", got)
	}
}

func TestControlsAndUnmappable(t *testing.T) {
	cp := ByCCSID(37)
	tests := []struct {
		in   string
		want []byte
	}{
		{"\x00", []byte{0x40}},
		{"\x11", []byte{0x40}},
		{"\t\r\n", []byte{0x40, 0x40, 0x40}},
		{"\x1b[0m", []byte{0x40, 0xBA, 0xF0, 0x94}},
		{"\u0085\u009f\x7f", []byte{0x40, 0x40, 0x40}},
		{"日", []byte{0x6F}},    // not in 037: '?'
		{"\xff", []byte{0x6F}}, // invalid UTF-8
		{"", []byte{}},
	}
	for _, tt := range tests {
		got := cp.Encode(tt.in)
		if !bytes.Equal(got, tt.want) {
			t.Errorf("Encode(%q) = % X, want % X", tt.in, got, tt.want)
		}
	}
}

func TestDecodeSpecialBytes(t *testing.T) {
	cp := ByCCSID(37)
	if got := cp.Decode([]byte{0x00, 0x1C, 0x3F, 0xC1, 0x11, 0xFF}); got != "   A  " {
		t.Errorf("Decode = %q", got)
	}
	// 424 leaves some positions unassigned.
	cp424 := ByCCSID(424)
	var unassigned byte
	for b := 0x40; b <= 0xFF; b++ {
		if cp424.load().sbcsDec[b] == utf8.RuneError {
			unassigned = byte(b)
			break
		}
	}
	if unassigned == 0 {
		t.Fatal("expected an unassigned byte in 424")
	}
	if got := cp424.Decode([]byte{unassigned}); got != "�" {
		t.Errorf("424 Decode(%02X) = %q, want U+FFFD", unassigned, got)
	}
}

// checkScreenSafe verifies the Encode guarantees: no 0x11 anywhere,
// nothing below 0x40 outside a shift run, SO/SI balanced and only on
// mixed pages, and double-byte runs made of whole 2-byte characters.
func checkScreenSafe(t *testing.T, cp *Codepage, in string, b []byte) {
	t.Helper()
	inDBCS := false
	runLen := 0
	for i, x := range b {
		switch {
		case x == 0x11:
			t.Fatalf("%s: Encode(%q) produced 0x11 at %d: % X", cp, in, i, b)
		case x == SO:
			if !cp.DBCS() || inDBCS {
				t.Fatalf("%s: Encode(%q) unexpected SO at %d: % X", cp, in, i, b)
			}
			inDBCS, runLen = true, 0
		case x == SI:
			if !inDBCS || runLen == 0 || runLen%2 != 0 {
				t.Fatalf("%s: Encode(%q) bad SI at %d: % X", cp, in, i, b)
			}
			inDBCS = false
		case x < 0x40:
			t.Fatalf("%s: Encode(%q) byte %02X at %d: % X", cp, in, x, i, b)
		default:
			if inDBCS {
				runLen++
			}
		}
	}
	if inDBCS {
		t.Fatalf("%s: Encode(%q) left SO open: % X", cp, in, b)
	}
}

// randomString mixes controls, ASCII, Latin-1, CJK, Hangul, emoji and
// invalid UTF-8 bytes.
func randomString(rng *rand.Rand) string {
	pools := [][2]rune{
		{0x00, 0x1F}, {0x20, 0x7E}, {0x7F, 0x9F}, {0xA0, 0xFF},
		{0x0370, 0x04FF}, {0x3000, 0x30FF}, {0x4E00, 0x9FFF},
		{0xAC00, 0xD7A3}, {0xFF00, 0xFFEF}, {0x1F300, 0x1F64F},
	}
	var b strings.Builder
	n := rng.Intn(40)
	for i := 0; i < n; i++ {
		if rng.Intn(30) == 0 {
			b.WriteByte(0x80 + byte(rng.Intn(0x40))) // stray continuation byte
			continue
		}
		p := pools[rng.Intn(len(pools))]
		b.WriteRune(p[0] + rune(rng.Intn(int(p[1]-p[0]+1))))
	}
	return b.String()
}

func TestEncodeScreenSafe(t *testing.T) {
	rng := rand.New(rand.NewSource(5250))
	pages := allPages(t)
	for i := 0; i < 3000; i++ {
		s := randomString(rng)
		for _, cp := range pages {
			b := cp.Encode(s)
			checkScreenSafe(t, cp, s, b)
			if got := cp.Cells(s); got != len(b) {
				t.Fatalf("%s: Cells(%q) = %d, len(Encode) = %d", cp, s, got, len(b))
			}
		}
	}
}

// Every character the terminal can send must survive Decode -> Encode ->
// Decode unchanged (modulo controls, which Decode already blanks).
func TestDecodeEncodeStable(t *testing.T) {
	for _, cp := range allPages(t) {
		for b := 0x40; b <= 0xFF; b++ {
			s := cp.Decode([]byte{byte(b)})
			if s == "�" {
				continue
			}
			if got := cp.Decode(cp.Encode(s)); got != s {
				t.Errorf("%s: byte %02X -> %q -> %q", cp, b, s, got)
			}
		}
		if !cp.DBCS() {
			continue
		}
		mapped := 0
		for lead := 0x40; lead <= 0xFE; lead++ {
			for trail := 0x40; trail <= 0xFE; trail++ {
				in := []byte{SO, byte(lead), byte(trail), SI}
				s := cp.Decode(in)
				if s == "�" {
					continue
				}
				mapped++
				enc := cp.Encode(s)
				checkScreenSafe(t, cp, s, enc)
				if got := cp.Decode(enc); got != s {
					t.Errorf("%s: %02X%02X -> %q -> % X -> %q", cp, lead, trail, s, enc, got)
				}
			}
		}
		if mapped < 5000 {
			t.Errorf("%s: only %d double-byte codes decode", cp, mapped)
		}
	}
}

func TestDBCSRoundTrip(t *testing.T) {
	tests := []struct {
		ccsid int
		in    string
		want  []byte // nil skips the exact-bytes check
	}{
		{930, "日本語", []byte{SO, 0x45, 0x62, 0x45, 0x66, 0x48, 0xE7, SI}},
		{939, "日本語", []byte{SO, 0x45, 0x62, 0x45, 0x66, 0x48, 0xE7, SI}},
		{1390, "日本語", []byte{SO, 0x45, 0x62, 0x45, 0x66, 0x48, 0xE7, SI}},
		{1399, "日本語", []byte{SO, 0x45, 0x62, 0x45, 0x66, 0x48, 0xE7, SI}},
		{939, "Aあ", []byte{0xC1, SO, 0x44, 0x81, SI}},
		{939, "abc 日本 xyz", nil},
		{930, "ｶﾀｶﾅ and 漢字", nil},
		{933, "한국", []byte{SO, 0xD0, 0x65, 0x8A, 0x82, SI}},
		{1364, "한국어 Korean", nil},
		{935, "中文", []byte{SO, 0x5B, 0xCF, 0x57, 0xC3, SI}},
		{1388, "简体中文 test", nil},
		{937, "中文", []byte{SO, 0x4C, 0x84, 0x4C, 0xC5, SI}},
		{1371, "繁體中文 test", nil},
		{939, "　", []byte{SO, 0x40, 0x40, SI}}, // ideographic space
	}
	for _, tt := range tests {
		cp := ByCCSID(tt.ccsid)
		got := cp.Encode(tt.in)
		if tt.want != nil && !bytes.Equal(got, tt.want) {
			t.Errorf("%s: Encode(%q) = % X, want % X", cp, tt.in, got, tt.want)
		}
		checkScreenSafe(t, cp, tt.in, got)
		if back := cp.Decode(got); back != tt.in {
			t.Errorf("%s: Decode(Encode(%q)) = %q", cp, tt.in, back)
		}
	}
}

func TestDBCSSubstitution(t *testing.T) {
	cp := ByCCSID(939)
	// U+1F600 is wide and unmappable: DBCS substitution inside a run.
	// U+0100 is narrow and unmappable: single-byte '?'.
	got := cp.Encode("😀Ā")
	want := []byte{SO, 0xFE, 0xFE, SI, 0x6F}
	if !bytes.Equal(got, want) {
		t.Errorf("Encode = % X, want % X", got, want)
	}
}

func TestDecodeDBCSEdgeCases(t *testing.T) {
	cp := ByCCSID(939)
	tests := []struct {
		in   []byte
		want string
	}{
		{[]byte{SO, 0x45, 0x62}, "日"},                   // SO never closed
		{[]byte{SO, 0x45}, "�"},                         // lone lead byte
		{[]byte{SO, 0x45, 0x00, SI}, "� "},              // trail byte is a null
		{[]byte{0x00, SO, 0x40, 0x40, SI, 0xC1}, " 　A"}, // SO/SI dropped
		{[]byte{SI, 0xC1}, "A"},                         // stray SI
	}
	for _, tt := range tests {
		if got := cp.Decode(tt.in); got != tt.want {
			t.Errorf("Decode(% X) = %q, want %q", tt.in, got, tt.want)
		}
	}
	// SBCS pages treat 0x0E/0x0F as plain control bytes.
	if got := ByCCSID(37).Decode([]byte{SO, 0xC1, SI}); got != " A " {
		t.Errorf("037 Decode = %q", got)
	}
}

func TestCells(t *testing.T) {
	tests := []struct {
		ccsid int
		in    string
		want  int
	}{
		{939, "Aあ", 5}, // A, SO, あ(2), SI
		{939, "ABC", 3},
		{939, "日本語", 8},
		{939, "a日b本", 1 + 4 + 1 + 4},
		{37, "日本語", 3},
		{37, "", 0},
	}
	for _, tt := range tests {
		if got := ByCCSID(tt.ccsid).Cells(tt.in); got != tt.want {
			t.Errorf("CP%d Cells(%q) = %d, want %d", tt.ccsid, tt.in, got, tt.want)
		}
	}
}

func TestEncodeCells(t *testing.T) {
	cp := ByCCSID(939)
	tests := []struct {
		in   string
		n    int
		want []byte
	}{
		{"Aあ", 5, []byte{0xC1, SO, 0x44, 0x81, SI}},
		{"Aあ", 4, []byte{0xC1}}, // SO+2+SI needs 4 more
		{"あ", 3, []byte{}},      // needs 4
		{"あ", 4, []byte{SO, 0x44, 0x81, SI}},
		{"日本語", 7, []byte{SO, 0x45, 0x62, 0x45, 0x66, SI}},
		{"日本A", 6, []byte{SO, 0x45, 0x62, 0x45, 0x66, SI}}, // no room for A after SI
		{"日本A", 7, []byte{SO, 0x45, 0x62, 0x45, 0x66, SI, 0xC1}},
		{"ABC", 2, []byte{0xC1, 0xC2}},
		{"ABC", 0, nil},
		{"ABC", -1, nil},
	}
	for _, tt := range tests {
		got, n := cp.EncodeCells(tt.in, tt.n)
		if !bytes.Equal(got, tt.want) || n != len(tt.want) {
			t.Errorf("EncodeCells(%q, %d) = % X (%d), want % X (%d)",
				tt.in, tt.n, got, n, tt.want, len(tt.want))
		}
	}
}

// For every budget, EncodeCells must stay within it, be screen safe, and
// be a prefix-respecting truncation of the full encoding.
func TestEncodeCellsProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(1980))
	pages := []*Codepage{ByCCSID(37), ByCCSID(930), ByCCSID(939), ByCCSID(933), ByCCSID(1388)}
	for i := 0; i < 500; i++ {
		s := randomString(rng)
		for _, cp := range pages {
			full := cp.Encode(s)
			for n := 0; n <= len(full)+2; n++ {
				got, used := cp.EncodeCells(s, n)
				if used != len(got) || used > n {
					t.Fatalf("%s: EncodeCells(%q, %d) used %d, len %d", cp, s, n, used, len(got))
				}
				checkScreenSafe(t, cp, s, got)
				if n >= len(full) && !bytes.Equal(got, full) {
					t.Fatalf("%s: EncodeCells(%q, %d) = % X, want full % X", cp, s, n, got, full)
				}
				// Whatever was kept must decode to a prefix of the
				// full decoded text.
				if !strings.HasPrefix(cp.Decode(full), cp.Decode(got)) {
					t.Fatalf("%s: EncodeCells(%q, %d) is not a prefix", cp, s, n)
				}
			}
		}
	}
}

func TestConcurrentLoad(t *testing.T) {
	// A fresh page, so the race detector sees the first load happen
	// on several goroutines at once.
	cp := &Codepage{id: "933", ccsid: 933, dbcs: true, file: ByCCSID(933).file}
	done := make(chan string)
	for i := 0; i < 8; i++ {
		go func() { done <- cp.Decode(cp.Encode("한국 ok")) }()
	}
	for i := 0; i < 8; i++ {
		if got := <-done; got != "한국 ok" {
			t.Errorf("got %q", got)
		}
	}
}

func BenchmarkEncode037(b *testing.B) {
	cp := ByCCSID(37)
	s := strings.Repeat("Hello, World! 0123456789 ", 4)
	for i := 0; i < b.N; i++ {
		cp.Encode(s)
	}
}

func BenchmarkLoad1388(b *testing.B) {
	data, _ := tableFS.ReadFile("tables/" + ByCCSID(1388).file)
	for i := 0; i < b.N; i++ {
		if _, err := parseTables(data); err != nil {
			b.Fatal(err)
		}
	}
}
