// Command generate builds the compact EBCDIC code page tables used by
// package codepage from ICU .ucm mapping files.
//
// Usage (normally via "go generate" in internal/codepage):
//
//	go run ./generate -in /path/to/ucm -out .
//	go run ./generate -in /path/to/ucm -out . -fetch
//
// With -fetch, any .ucm file missing from the -in directory is downloaded
// from GitHub first. The generated tables are committed to the repository so
// that normal builds never need the network or the .ucm files.
//
// Output:
//
//	<out>/tables/cpNNNNN.bin  one binary table per code page (format below)
//	<out>/zz_pages.go         the registry of pages compiled into the package
//
// Binary table format (all multi-byte integers big-endian):
//
//	magic    [4]byte  "E5CP"
//	version  uint8    1
//	flags    uint8    bit 0 set for mixed SBCS/DBCS (SO/SI) pages
//	sbcsSub  uint8    single-byte substitution (the page's own '?')
//	dbcsSub  uint16   double-byte substitution (0 on SBCS pages)
//	three sections, in order: round-trip, decode-only, encode-only
//
// Each section is a uvarint entry count followed by that many entries sorted
// by (code, rune). An entry is stored as two deltas against the previous
// entry of the same section: uvarint(code-prevCode) and varint(rune-prevRune).
// Codes below 0x100 are single-byte codes; codes 0x100 and above are
// double-byte codes (lead<<8 | trail). Most DBCS tables walk the code space in
// order and the Unicode values move in small steps, so the deltas are
// usually one or two bytes each.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// page describes one code page to generate.
type page struct {
	ccsid int
	file  string // .ucm file name
	url   string // where -fetch downloads it from
	dbcs  bool
}

const (
	icuData = "https://raw.githubusercontent.com/unicode-org/icu-data/main/charset/data/ucm/"
	// The icu-data copies of ibm-939_P120-1999 and ibm-1399_P110-2003 carry
	// the Katakana single-byte half of 930/1390 rather than the Latin
	// lowercase half that 939/1399 actually use, so those two come from
	// the mapping files ICU itself builds from.
	icu4c = "https://raw.githubusercontent.com/unicode-org/icu/main/icu4c/source/data/mappings/"
)

func sbcs(ccsid int, file string) page {
	return page{ccsid: ccsid, file: file, url: icuData + file}
}

func mixed(ccsid int, file, base string) page {
	return page{ccsid: ccsid, file: file, url: base + file, dbcs: true}
}

var pages = []page{
	sbcs(37, "ibm-37_P100-1999.ucm"),
	sbcs(273, "ibm-273_P100-1999.ucm"),
	sbcs(277, "ibm-277_P100-1999.ucm"),
	sbcs(278, "ibm-278_P100-1999.ucm"),
	sbcs(280, "ibm-280_P100-1999.ucm"),
	sbcs(284, "ibm-284_P100-1999.ucm"),
	sbcs(285, "ibm-285_P100-1999.ucm"),
	sbcs(297, "ibm-297_P100-1999.ucm"),
	sbcs(420, "ibm-420_X120-1999.ucm"),
	sbcs(424, "ibm-424_P100-1995.ucm"),
	sbcs(500, "ibm-500_P100-1999.ucm"),
	sbcs(870, "ibm-870_P100-1999.ucm"),
	sbcs(871, "ibm-871_P100-1999.ucm"),
	sbcs(875, "ibm-875_P100-1995.ucm"),
	sbcs(880, "ibm-880_P100-1995.ucm"),
	sbcs(1025, "ibm-1025_P100-1995.ucm"),
	sbcs(1026, "ibm-1026_P100-1995.ucm"),
	sbcs(1047, "ibm-1047_P100-1995.ucm"),
	sbcs(1140, "ibm-1140_P100-1997.ucm"),
	sbcs(1141, "ibm-1141_P100-1997.ucm"),
	sbcs(1142, "ibm-1142_P100-1997.ucm"),
	sbcs(1143, "ibm-1143_P100-1997.ucm"),
	sbcs(1144, "ibm-1144_P100-1997.ucm"),
	sbcs(1145, "ibm-1145_P100-1997.ucm"),
	sbcs(1146, "ibm-1146_P100-1997.ucm"),
	sbcs(1147, "ibm-1147_P100-1997.ucm"),
	sbcs(1148, "ibm-1148_P100-1997.ucm"),
	sbcs(1149, "ibm-1149_P100-1997.ucm"),
	sbcs(1153, "ibm-1153_P100-1999.ucm"),
	sbcs(1154, "ibm-1154_P100-1999.ucm"),
	sbcs(1160, "ibm-1160_P100-1999.ucm"),
	mixed(930, "ibm-930_P120-1999.ucm", icuData),
	mixed(933, "ibm-933_P110-1999.ucm", icuData),
	mixed(935, "ibm-935_P110-1999.ucm", icuData),
	mixed(937, "ibm-937_P110-1999.ucm", icuData),
	mixed(939, "ibm-939_P120-1999.ucm", icu4c),
	mixed(1364, "ibm-1364_P110-2007.ucm", icuData),
	mixed(1371, "ibm-1371_P100-1999.ucm", icuData),
	mixed(1388, "ibm-1388_P103-2001.ucm", icuData),
	mixed(1390, "ibm-1390_P110-2003.ucm", icuData),
	mixed(1399, "ibm-1399_P110-2003.ucm", icu4c),
}

func main() {
	in := flag.String("in", "", "directory holding the .ucm files")
	out := flag.String("out", ".", "codepage package directory to write into")
	fetch := flag.Bool("fetch", false, "download missing .ucm files into -in first")
	flag.Parse()

	if *in == "" {
		fmt.Fprintln(os.Stderr, "generate: -in is required (set UCMDIR when running go generate)")
		os.Exit(2)
	}
	if err := run(*in, *out, *fetch); err != nil {
		fmt.Fprintln(os.Stderr, "generate:", err)
		os.Exit(1)
	}
}

func run(in, out string, fetch bool) error {
	if fetch {
		if err := fetchMissing(in); err != nil {
			return err
		}
	}
	tableDir := filepath.Join(out, "tables")
	if err := os.MkdirAll(tableDir, 0o755); err != nil {
		return err
	}

	for _, p := range pages {
		m, err := parseFile(filepath.Join(in, p.file))
		if err != nil {
			return fmt.Errorf("%s: %w", p.file, err)
		}
		if m.dbcs != p.dbcs {
			return fmt.Errorf("%s: expected dbcs=%v, file says %v", p.file, p.dbcs, m.dbcs)
		}
		data, err := m.encode()
		if err != nil {
			return fmt.Errorf("%s: %w", p.file, err)
		}
		name := binName(p.ccsid)
		if err := os.WriteFile(filepath.Join(tableDir, name), data, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%-26s -> tables/%s %6d bytes (rt %d, dec-only %d, enc-only %d, skipped %d)\n",
			p.file, name, len(data), len(m.roundTrip), len(m.decodeOnly), len(m.encodeOnly), m.skipped)
	}
	return os.WriteFile(filepath.Join(out, "zz_pages.go"), registrySource(), 0o644)
}

func binName(ccsid int) string {
	return fmt.Sprintf("cp%05d.bin", ccsid)
}

// registrySource renders the Go file listing every generated page.
func registrySource() []byte {
	var b strings.Builder
	b.WriteString("// Code generated by go run ./generate; DO NOT EDIT.\n\n")
	b.WriteString("package codepage\n\n")
	b.WriteString("// pageList is every code page with a table under tables/.\n")
	b.WriteString("var pageList = []pageInfo{\n")
	for _, p := range pages {
		fmt.Fprintf(&b, "\t{ccsid: %d, dbcs: %v, file: %q, source: %q},\n",
			p.ccsid, p.dbcs, binName(p.ccsid), p.file)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}

// fetchMissing downloads every page's .ucm that is not already in dir.
func fetchMissing(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	for _, p := range pages {
		dst := filepath.Join(dir, p.file)
		if _, err := os.Stat(dst); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintln(os.Stderr, "fetching", p.url)
		if err := download(client, p.url, dst); err != nil {
			return fmt.Errorf("fetch %s: %w", p.file, err)
		}
	}
	return nil
}

func download(client *http.Client, url, dst string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	// Write to a temporary name first so an interrupted download never
	// leaves a truncated .ucm that a later run would trust.
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// sortEntries orders a section by code, then rune, as the format requires.
func sortEntries(es []entry) {
	sort.Slice(es, func(i, j int) bool {
		if es[i].code != es[j].code {
			return es[i].code < es[j].code
		}
		return es[i].r < es[j].r
	})
}
