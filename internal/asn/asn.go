// Package asn looks an IP address up in the iptoasn.com "ip2asn-combined" table (public domain, PDDL).
//
// The table is sorted ranges: "start<TAB>end<TAB>AS number<TAB>country<TAB>description" per line, IPv4 and IPv6 mixed,
// optionally gzip-compressed. Ranges are kept in flat arrays and found by binary search; a table of about 500k ranges
// needs a few tens of MB. AS 0 ("Not routed") rows are dropped.
package asn

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
)

// maxUnpacked bounds what a (possibly hostile) gzip stream may expand to.
const maxUnpacked = 256 << 20

// Info is one answer.
type Info struct {
	ASN uint32
	Org string
	CC  string
}

type v6 [16]byte

// DB is an immutable lookup table.
type DB struct {
	s4, e4 []uint32
	a4     []uint32 // index into as
	c4     []uint16
	s6, e6 []v6
	a6     []uint32
	c6     []uint16
	as     []uint32 // distinct AS numbers (index = id)
	org    []string // org per id
	rows   int
}

func cc(s string) uint16 {
	if len(s) != 2 {
		return 0
	}
	return uint16(s[0])<<8 | uint16(s[1])
}

func ccStr(c uint16) string {
	if c == 0 {
		return ""
	}
	return string([]byte{byte(c >> 8), byte(c)})
}

// Len is the number of ranges.
func (d *DB) Len() int { return len(d.s4) + len(d.s6) }

// Parse reads a table from r (gzip is detected by its magic bytes).
func Parse(r io.Reader) (*DB, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	if m, _ := br.Peek(2); len(m) == 2 && m[0] == 0x1f && m[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		br = bufio.NewReaderSize(io.LimitReader(gz, maxUnpacked+1), 64<<10)
	}
	d := &DB{}
	ids := map[uint32]uint32{}
	var read int64
	for {
		line, err := br.ReadString('\n')
		read += int64(len(line))
		if read > maxUnpacked {
			return nil, errors.New("asn table is too large")
		}
		if t := strings.TrimSpace(line); t != "" && t[0] != '#' {
			if e := d.add(t, ids); e != nil && !errors.Is(e, errSkip) {
				return nil, fmt.Errorf("asn table: %w", e)
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}
	if d.Len() == 0 {
		return nil, errors.New("asn table has no ranges")
	}
	d.sortAll()
	return d, nil
}

var errSkip = errors.New("skip")

func (d *DB) add(line string, ids map[uint32]uint32) error {
	f := strings.SplitN(line, "\t", 6)
	if len(f) < 5 {
		return errors.New("bad line")
	}
	start, err1 := netip.ParseAddr(f[0])
	end, err2 := netip.ParseAddr(f[1])
	n, err3 := strconv.ParseUint(f[2], 10, 32)
	if err1 != nil || err2 != nil || err3 != nil || start.Is4() != end.Is4() {
		return errors.New("bad line")
	}
	if n == 0 {
		return errSkip
	}
	asn := uint32(n)
	id, ok := ids[asn]
	if !ok {
		id = uint32(len(d.as))
		ids[asn] = id
		d.as = append(d.as, asn)
		d.org = append(d.org, strings.Clone(f[4]))
	}
	c := cc(f[3])
	if start.Is4() {
		a, b := start.As4(), end.As4()
		d.s4 = append(d.s4, be32(a))
		d.e4 = append(d.e4, be32(b))
		d.a4 = append(d.a4, id)
		d.c4 = append(d.c4, c)
	} else {
		d.s6 = append(d.s6, start.As16())
		d.e6 = append(d.e6, end.As16())
		d.a6 = append(d.a6, id)
		d.c6 = append(d.c6, c)
	}
	return nil
}

func be32(a [4]byte) uint32 {
	return uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
}

func (d *DB) sortAll() {
	sort.Sort(&by4{d})
	sort.Sort(&by6{d})
}

type by4 struct{ d *DB }

func (b *by4) Len() int           { return len(b.d.s4) }
func (b *by4) Less(i, j int) bool { return b.d.s4[i] < b.d.s4[j] }
func (b *by4) Swap(i, j int) {
	d := b.d
	d.s4[i], d.s4[j] = d.s4[j], d.s4[i]
	d.e4[i], d.e4[j] = d.e4[j], d.e4[i]
	d.a4[i], d.a4[j] = d.a4[j], d.a4[i]
	d.c4[i], d.c4[j] = d.c4[j], d.c4[i]
}

type by6 struct{ d *DB }

func (b *by6) Len() int           { return len(b.d.s6) }
func (b *by6) Less(i, j int) bool { return bytes.Compare(b.d.s6[i][:], b.d.s6[j][:]) < 0 }
func (b *by6) Swap(i, j int) {
	d := b.d
	d.s6[i], d.s6[j] = d.s6[j], d.s6[i]
	d.e6[i], d.e6[j] = d.e6[j], d.e6[i]
	d.a6[i], d.a6[j] = d.a6[j], d.a6[i]
	d.c6[i], d.c6[j] = d.c6[j], d.c6[i]
}

// Load reads a table file.
func Load(path string) (*DB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Parse(f)
}

// Lookup returns the entry covering ip, if any. A nil DB knows nothing.
func (d *DB) Lookup(ip netip.Addr) (Info, bool) {
	if d == nil || !ip.IsValid() {
		return Info{}, false
	}
	ip = ip.Unmap()
	if ip.Is4() {
		a := ip.As4()
		x := be32(a)
		i := sort.Search(len(d.s4), func(i int) bool { return d.s4[i] > x }) - 1
		if i >= 0 && x <= d.e4[i] {
			return d.info(d.a4[i], d.c4[i]), true
		}
		return Info{}, false
	}
	a := ip.As16()
	i := sort.Search(len(d.s6), func(i int) bool { return bytes.Compare(d.s6[i][:], a[:]) > 0 }) - 1
	if i >= 0 && bytes.Compare(a[:], d.e6[i][:]) <= 0 {
		return d.info(d.a6[i], d.c6[i]), true
	}
	return Info{}, false
}

func (d *DB) info(id uint32, c uint16) Info {
	return Info{ASN: d.as[id], Org: d.org[id], CC: ccStr(c)}
}
