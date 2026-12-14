package raster

import (
	"bytes"
	"encoding/binary"
	"math"
)

// OptimizeJPEG returns a smaller JPEG with the same coefficients, hence the
// same pixels, or ok false when it finds none. It rebuilds the Huffman
// tables of every scan from the scan's own symbol counts, the lossless
// optimization jpegtran -optimize does. Quantization tables, the frame and
// the scans' bits other than the Huffman codes stay as they are; so do the
// ICC profile (APP2), Adobe's color transform flag (APP14) and EXIF
// (APP1, which carries the orientation). Comments, XMP and Photoshop's
// resource block (APP13) go. Only baseline and extended sequential
// Huffman JPEGs are handled; progressive and arithmetic ones are left
// alone.
func OptimizeJPEG(in []byte) (out []byte, ok bool) {
	defer func() {
		// A malformed scan must never take the optimizer down.
		if recover() != nil {
			out, ok = nil, false
		}
	}()
	if len(in) < 4 || in[0] != 0xFF || in[1] != 0xD8 {
		return nil, false
	}
	var b bytes.Buffer
	b.Write(in[:2])
	var (
		fr      frame
		haveSOF bool
		restart int
		huff    [8]*huffTable // indexed like token.table
		p       = 2
		sawScan bool
	)
	for {
		// Markers may be preceded by any number of 0xFF fill bytes.
		if p >= len(in) || in[p] != 0xFF {
			return nil, false
		}
		for p < len(in) && in[p] == 0xFF {
			p++
		}
		if p >= len(in) {
			return nil, false
		}
		m := in[p]
		p++
		if m == 0xD9 { // EOI
			if p != len(in) {
				return nil, false
			}
			b.Write([]byte{0xFF, 0xD9})
			break
		}
		if m == 0x01 || (m >= 0xD0 && m <= 0xD8) {
			return nil, false // stray standalone marker
		}
		if p+2 > len(in) {
			return nil, false
		}
		n := int(binary.BigEndian.Uint16(in[p:]))
		if n < 2 || p+n > len(in) {
			return nil, false
		}
		seg := in[p+2 : p+n]
		whole := in[p-2 : p+n]
		p += n
		switch {
		case m == 0xC0 || m == 0xC1: // baseline, extended sequential Huffman
			if haveSOF {
				return nil, false
			}
			var ok bool
			if fr, ok = parseFrame(seg); !ok {
				return nil, false
			}
			haveSOF = true
			b.Write(whole)
		case m >= 0xC2 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC, m == 0xDC:
			// Progressive, lossless, arithmetic; DNL: height defined after
			// the scan.
			return nil, false
		case m == 0xC4: // DHT: read, then regenerated before each scan
			if !parseDHT(seg, &huff) {
				return nil, false
			}
		case m == 0xDD: // DRI
			if len(seg) != 2 {
				return nil, false
			}
			restart = int(binary.BigEndian.Uint16(seg))
			b.Write(whole)
		case m == 0xFE || m == 0xED || (m == 0xE1 && bytes.HasPrefix(seg, []byte("http://ns.adobe.com/xap/1.0/\x00"))):
			// Comment, Photoshop resources, XMP: not drawn.
		case m == 0xDA: // SOS
			if !haveSOF {
				return nil, false
			}
			sc, ok := parseScan(seg, fr)
			if !ok {
				return nil, false
			}
			end := scanEnd(in, p)
			if end < 0 {
				return nil, false
			}
			toks, ok := decodeScan(in[p:end], fr, sc, restart, &huff, nil)
			if !ok {
				return nil, false
			}
			tables := optimalTables(toks)
			writeDHT(&b, tables)
			b.Write(whole)
			data := encodeScan(toks, tables)
			// Read the scan back with the new tables: the same symbols and
			// bits must come out, or the image is left alone.
			var dec [8]*huffTable
			for i, t := range tables {
				if t != nil {
					dec[i] = t.dec
				}
			}
			if _, ok := decodeScan(data, fr, sc, restart, &dec, toks); !ok {
				return nil, false
			}
			b.Write(data)
			p = end
			sawScan = true
		default:
			b.Write(whole)
		}
	}
	if !sawScan || b.Len() >= len(in) {
		return nil, false
	}
	return b.Bytes(), true
}

type component struct {
	id   byte
	h, v int
}

type frame struct {
	width, height int
	hmax, vmax    int
	comps         []component
}

func parseFrame(seg []byte) (frame, bool) {
	if len(seg) < 6 {
		return frame{}, false
	}
	f := frame{height: int(binary.BigEndian.Uint16(seg[1:])), width: int(binary.BigEndian.Uint16(seg[3:]))}
	nc := int(seg[5])
	if f.width == 0 || f.height == 0 || nc == 0 || nc > 4 || len(seg) != 6+3*nc {
		return frame{}, false
	}
	// The token stream holds at most one entry per coefficient.
	if uint64(f.width)*uint64(f.height)*uint64(nc) > maxRaw {
		return frame{}, false
	}
	for i := range nc {
		c := component{id: seg[6+3*i], h: int(seg[7+3*i] >> 4), v: int(seg[7+3*i] & 15)}
		if c.h < 1 || c.h > 4 || c.v < 1 || c.v > 4 {
			return frame{}, false
		}
		f.hmax, f.vmax = max(f.hmax, c.h), max(f.vmax, c.v)
		f.comps = append(f.comps, c)
	}
	return f, true
}

type scanComp struct {
	comp int // index in frame.comps
	// The DC and AC tables, numbered like token.table: 0-3 and 4-7.
	td, ta int
}

type scan struct {
	comps []scanComp
}

func parseScan(seg []byte, f frame) (scan, bool) {
	if len(seg) < 1 {
		return scan{}, false
	}
	ns := int(seg[0])
	if ns < 1 || ns > 4 || len(seg) != 4+2*ns {
		return scan{}, false
	}
	var s scan
	for i := range ns {
		id, t := seg[1+2*i], seg[2+2*i]
		ci := -1
		for j, c := range f.comps {
			if c.id == id {
				ci = j
			}
		}
		if ci < 0 || t>>4 > 3 || t&15 > 3 {
			return scan{}, false
		}
		s.comps = append(s.comps, scanComp{comp: ci, td: int(t >> 4), ta: 4 + int(t&15)})
	}
	ss, se, a := seg[1+2*ns], seg[2+2*ns], seg[3+2*ns]
	if ss != 0 || se != 63 || a != 0 {
		return scan{}, false
	}
	return s, true
}

// scanEnd returns where the entropy-coded data starting at p ends: at the
// first marker other than a stuffed 0xFF00 or a restart marker.
func scanEnd(in []byte, p int) int {
	for i := p; i+1 < len(in); i++ {
		if in[i] != 0xFF {
			continue
		}
		next := in[i+1]
		if next == 0 || (next >= 0xD0 && next <= 0xD7) {
			i++
			continue
		}
		if next == 0xFF {
			continue // fill byte before a marker
		}
		return i
	}
	return -1
}

type huffTable struct {
	counts  [17]int // counts[l]: codes of length l
	symbols []byte
	mincode [18]int
	maxcode [18]int
	valptr  [18]int
	// lut decodes the codes of up to lutBits bits in one lookup: the
	// entry holds length<<8 | symbol, 0 for longer codes.
	lut [1 << lutBits]uint16
}

const lutBits = 9

func newHuffTable(counts [17]int, symbols []byte) (*huffTable, bool) {
	t := &huffTable{counts: counts, symbols: symbols}
	code, k := 0, 0
	for l := 1; l <= 16; l++ {
		t.valptr[l] = k
		t.mincode[l] = code
		code += counts[l]
		k += counts[l]
		t.maxcode[l] = code - 1
		if counts[l] == 0 {
			t.maxcode[l] = -1
		}
		if code > 1<<l {
			return nil, false // over-subscribed
		}
		code <<= 1
	}
	if k != len(symbols) {
		return nil, false
	}
	t.maxcode[17] = 1 << 30
	code, k = 0, 0
	for l := 1; l <= lutBits; l++ {
		for range counts[l] {
			shift := uint(lutBits - l)
			for i := code << shift; i < (code+1)<<shift; i++ {
				t.lut[i] = uint16(l<<8) | uint16(symbols[k])
			}
			code++
			k++
		}
		code <<= 1
	}
	return t, true
}

func parseDHT(seg []byte, huff *[8]*huffTable) bool {
	for len(seg) > 0 {
		if len(seg) < 17 {
			return false
		}
		tc, th := seg[0]>>4, seg[0]&15
		if tc > 1 || th > 3 {
			return false
		}
		var counts [17]int
		total := 0
		for l := 1; l <= 16; l++ {
			counts[l] = int(seg[l])
			total += counts[l]
		}
		if total > 256 || len(seg) < 17+total {
			return false
		}
		t, ok := newHuffTable(counts, append([]byte(nil), seg[17:17+total]...))
		if !ok {
			return false
		}
		huff[4*tc+th] = t
		seg = seg[17+total:]
	}
	return true
}

// A token is one Huffman symbol with its extra bits, or a restart marker.
// table is 0-3 for DC tables, 4-7 for AC tables, 8 for a restart.
type token struct {
	table  uint8
	symbol uint8
	nbits  uint8
	bits   uint16
}

const restartToken = 8

// bitReader reads entropy-coded bits, unstuffing 0xFF00. It stops filling
// at a marker: reading past the scan's real bits is a fault.
type bitReader struct {
	data  []byte
	pos   int
	acc   uint64
	nacc  int
	fault bool
}

func (r *bitReader) fill() {
	for r.nacc <= 56 && r.pos < len(r.data) {
		c := r.data[r.pos]
		if c == 0xFF {
			if r.pos+1 >= len(r.data) || r.data[r.pos+1] != 0 {
				return // a marker: the bits stop here
			}
			r.pos++
		}
		r.pos++
		r.acc = r.acc<<8 | uint64(c)
		r.nacc += 8
	}
}

func (r *bitReader) bits(n int) uint16 {
	if n == 0 {
		return 0
	}
	if r.nacc < n {
		r.fill()
		if r.nacc < n {
			r.fault = true
			return 0
		}
	}
	r.nacc -= n
	return uint16(r.acc>>uint(r.nacc)) & (1<<uint(n) - 1)
}

func (r *bitReader) decode(t *huffTable) (uint8, bool) {
	if r.nacc < lutBits {
		r.fill()
	}
	if r.nacc >= lutBits {
		if e := t.lut[(r.acc>>uint(r.nacc-lutBits))&(1<<lutBits-1)]; e != 0 {
			r.nacc -= int(e >> 8)
			return uint8(e), true
		}
	}
	code := int(r.bits(1))
	for l := 1; l <= 16; l++ {
		if r.fault {
			return 0, false
		}
		if code <= t.maxcode[l] {
			return t.symbols[t.valptr[l]+code-t.mincode[l]], true
		}
		code = code<<1 | int(r.bits(1))
	}
	return 0, false
}

// restart drops the padding bits of the last byte and skips the expected
// RSTm marker.
func (r *bitReader) restart(m int) bool {
	if r.nacc >= 8 {
		return false // whole bytes left before the marker
	}
	r.nacc = 0
	if r.pos+1 >= len(r.data) || r.data[r.pos] != 0xFF || r.data[r.pos+1] != byte(0xD0+m) {
		return false
	}
	r.pos += 2
	return true
}

// mcuLayout returns how many MCUs a scan holds and, per scan component, how
// many blocks each MCU carries.
func mcuLayout(f frame, s scan) (mcus int, blocks []int) {
	if len(s.comps) == 1 {
		c := f.comps[s.comps[0].comp]
		w := (ceilDiv(f.width*c.h, f.hmax) + 7) / 8
		h := (ceilDiv(f.height*c.v, f.vmax) + 7) / 8
		return w * h, []int{1}
	}
	mx := ceilDiv(f.width, 8*f.hmax)
	my := ceilDiv(f.height, 8*f.vmax)
	for _, sc := range s.comps {
		c := f.comps[sc.comp]
		blocks = append(blocks, c.h*c.v)
	}
	return mx * my, blocks
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }

// decodeScan reads a scan's tokens. With want set, it checks them against
// want as it goes instead of collecting them.
func decodeScan(data []byte, f frame, s scan, restart int, huff *[8]*huffTable, want []token) ([]token, bool) {
	for _, sc := range s.comps {
		if huff[sc.td] == nil || huff[sc.ta] == nil {
			return nil, false
		}
	}
	mcus, blocks := mcuLayout(f, s)
	r := &bitReader{data: data}
	var toks []token
	if want == nil {
		toks = make([]token, 0, 3*len(data))
	}
	n := 0
	emit := func(t token) bool {
		if want == nil {
			toks = append(toks, t)
			return true
		}
		if n >= len(want) || want[n] != t {
			return false
		}
		n++
		return true
	}
	rst := 0
	for mcu := range mcus {
		if restart > 0 && mcu > 0 && mcu%restart == 0 {
			if !r.restart(rst) {
				return nil, false
			}
			rst = (rst + 1) & 7
			if !emit(token{table: restartToken}) {
				return nil, false
			}
		}
		for i, sc := range s.comps {
			for range blocks[i] {
				sym, ok := r.decode(huff[sc.td])
				if !ok || sym > 15 {
					return nil, false
				}
				if !emit(token{table: uint8(sc.td), symbol: sym, nbits: sym, bits: r.bits(int(sym))}) {
					return nil, false
				}
				for k := 1; k < 64; {
					rs, ok := r.decode(huff[sc.ta])
					if !ok {
						return nil, false
					}
					size := rs & 15
					if !emit(token{table: uint8(sc.ta), symbol: rs, nbits: size, bits: r.bits(int(size))}) {
						return nil, false
					}
					if size == 0 {
						if rs == 0xF0 {
							if k += 16; k > 64 {
								return nil, false
							}
							continue
						}
						if rs != 0 {
							return nil, false
						}
						break // end of block
					}
					k += int(rs>>4) + 1
					if k > 64 {
						return nil, false
					}
				}
			}
		}
		if r.fault {
			return nil, false
		}
	}
	// Only padding may remain: fewer than 8 one bits.
	if r.nacc >= 8 || r.acc&(1<<uint(r.nacc)-1) != 1<<uint(r.nacc)-1 || r.pos != len(data) {
		return nil, false
	}
	if want != nil && n != len(want) {
		return nil, false
	}
	return toks, true
}

type encTable struct {
	counts [17]int
	syms   []byte
	code   [256]uint16
	size   [256]uint8
	dec    *huffTable
}

// optimalTables builds, for every table the scan uses, the optimal
// JPEG Huffman code for its symbol counts (ITU T.81 annex K.2): code
// lengths limited to 16 bits, and no code made only of one bits.
func optimalTables(toks []token) [8]*encTable {
	var freq [8][257]int
	var used [8]bool
	for _, t := range toks {
		if t.table == restartToken {
			continue
		}
		freq[t.table][t.symbol]++
		used[t.table] = true
	}
	var out [8]*encTable
	for i := range 8 {
		if !used[i] {
			continue
		}
		counts, syms := genOptimal(freq[i])
		e := &encTable{counts: counts, syms: syms}
		code := 0
		k := 0
		for l := 1; l <= 16; l++ {
			for range counts[l] {
				e.code[syms[k]] = uint16(code)
				e.size[syms[k]] = uint8(l)
				code++
				k++
			}
			code <<= 1
		}
		e.dec, _ = newHuffTable(counts, syms)
		out[i] = e
	}
	return out
}

// genOptimal follows libjpeg's jpeg_gen_optimal_table, itself annex K.2.
func genOptimal(freq [257]int) (counts [17]int, syms []byte) {
	freq[256] = 1 // reserves the all-ones code
	var codesize [257]int
	var others [257]int
	for i := range others {
		others[i] = -1
	}
	for {
		c1 := leastFrequent(&freq, -1)
		c2 := leastFrequent(&freq, c1)
		if c2 < 0 {
			break
		}
		freq[c1] += freq[c2]
		freq[c2] = 0
		codesize[c1]++
		for others[c1] >= 0 {
			c1 = others[c1]
			codesize[c1]++
		}
		others[c1] = c2
		codesize[c2]++
		for others[c2] >= 0 {
			c2 = others[c2]
			codesize[c2]++
		}
	}
	var bits [33]int
	for i := 0; i <= 256; i++ {
		if codesize[i] > 0 {
			bits[codesize[i]]++
		}
	}
	for i := 32; i > 16; i-- {
		for bits[i] > 0 {
			j := i - 2
			for bits[j] == 0 {
				j--
			}
			bits[i] -= 2
			bits[i-1]++
			bits[j+1] += 2
			bits[j]--
		}
	}
	i := 16
	for bits[i] == 0 {
		i--
	}
	bits[i]-- // drop the reserved code
	copy(counts[1:], bits[1:17])
	for size := 1; size <= 32; size++ {
		for j := 0; j <= 255; j++ {
			if codesize[j] == size {
				syms = append(syms, byte(j))
			}
		}
	}
	return counts, syms
}

// leastFrequent returns the symbol of smallest nonzero frequency other than
// skip, the last one on a tie as libjpeg picks it; -1 when there is none.
func leastFrequent(freq *[257]int, skip int) int {
	c, v := -1, math.MaxInt
	for i, f := range freq {
		if f > 0 && f <= v && i != skip {
			c, v = i, f
		}
	}
	return c
}

func writeDHT(b *bytes.Buffer, tables [8]*encTable) {
	var seg []byte
	for i, t := range tables {
		if t == nil {
			continue
		}
		seg = append(seg, byte(i/4<<4|i%4)) // table class and number
		for l := 1; l <= 16; l++ {
			seg = append(seg, byte(t.counts[l]))
		}
		seg = append(seg, t.syms...)
	}
	b.Write([]byte{0xFF, 0xC4, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)})
	b.Write(seg)
}

type bitWriter struct {
	out  []byte
	acc  uint64
	nacc int
}

func (w *bitWriter) put(v uint32, n int) {
	w.acc = w.acc<<uint(n) | uint64(v)&(1<<uint(n)-1)
	w.nacc += n
	for w.nacc >= 8 {
		w.nacc -= 8
		c := byte(w.acc >> uint(w.nacc))
		w.out = append(w.out, c)
		if c == 0xFF {
			w.out = append(w.out, 0)
		}
	}
}

// flush pads the last byte with one bits.
func (w *bitWriter) flush() {
	if w.nacc > 0 {
		w.put(1<<uint(8-w.nacc)-1, 8-w.nacc)
	}
}

func encodeScan(toks []token, tables [8]*encTable) []byte {
	w := &bitWriter{out: make([]byte, 0, len(toks))}
	rst := 0
	for _, t := range toks {
		if t.table == restartToken {
			w.flush()
			w.out = append(w.out, 0xFF, byte(0xD0+rst))
			rst = (rst + 1) & 7
			continue
		}
		e := tables[t.table]
		w.put(uint32(e.code[t.symbol]), int(e.size[t.symbol]))
		if t.nbits > 0 {
			w.put(uint32(t.bits), int(t.nbits))
		}
	}
	w.flush()
	return w.out
}
