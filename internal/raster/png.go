// Package raster recompresses embedded raster images without changing a
// decoded pixel.
package raster

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
	"runtime"
	"sort"
	"sync"
)

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// maxRaw bounds the decompressed image data silk agrees to hold, so a small
// hostile file cannot inflate into gigabytes, and a huge image cannot
// stall the run.
const maxRaw = 64 << 20

// strongLimit is the largest raw image the strongest zlib level is spent on.
const strongLimit = 2 << 20

type chunk struct {
	typ  string
	data []byte
}

// droppedChunks carry text and timestamps: no renderer draws them.
var droppedChunks = map[string]bool{"tEXt": true, "zTXt": true, "iTXt": true, "tIME": true}

// typeBoundChunks are laid out for one color type. They go when the color
// type changes: tRNS is rebuilt, and bKGD (a viewer's backdrop), sBIT
// (original precision) and hIST (palette frequencies) draw nothing.
var typeBoundChunks = map[string]bool{"tRNS": true, "bKGD": true, "sBIT": true, "hIST": true}

// encoding is one way to store the pixels: a color type, a bit depth, the
// raw rows in that layout, and the PLTE and tRNS chunks it needs.
type encoding struct {
	ctype, depth byte
	raw          []byte
	rowLen, bpp  int
	plte, trns   []byte
	retyped      bool
}

// OptimizePNG returns a smaller PNG with the same pixels, or ok false when
// it finds none. The chunks that affect color (gamma, chromaticities, ICC
// profile, sRGB intent) stay byte for byte. The image data is refiltered
// and recompressed, and an 8-bit truecolor image with at most 256 distinct
// colors becomes indexed, its exact colors and alphas in PLTE and tRNS.
// Text and time chunks go. Interlaced images are left alone.
func OptimizePNG(in []byte) (out []byte, ok bool) {
	chunks, ok := parsePNG(in)
	if !ok {
		return nil, false
	}
	ih := chunks[0].data
	w, h := int(binary.BigEndian.Uint32(ih[0:4])), int(binary.BigEndian.Uint32(ih[4:8]))
	depth, ctype := ih[8], ih[9]
	if ih[10] != 0 || ih[11] != 0 || ih[12] != 0 {
		return nil, false
	}
	channels := map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}[ctype]
	if channels == 0 || w <= 0 || h <= 0 {
		return nil, false
	}
	switch depth {
	case 1, 2, 4, 8, 16:
	default:
		return nil, false
	}
	bits := uint64(w) * uint64(channels) * uint64(depth)
	rowLen := (bits + 7) / 8
	if rowLen > maxRaw || uint64(h)*(rowLen+1) > maxRaw {
		return nil, false
	}
	orig := encoding{ctype: ctype, depth: depth, rowLen: int(rowLen), bpp: max(1, channels*int(depth)/8)}

	var z []byte
	var trns []byte
	for _, c := range chunks {
		switch c.typ {
		case "IDAT":
			z = append(z, c.data...)
		case "tRNS":
			trns = c.data
		}
	}
	filtered, ok := inflate(z, h*(orig.rowLen+1))
	if !ok {
		return nil, false
	}
	if orig.raw, ok = unfilter(filtered, h, orig.rowLen, orig.bpp); !ok {
		return nil, false
	}

	// An indexed form stores a quarter (RGBA) or a third (RGB) of the
	// bytes, and wins whenever it exists: the truecolor trials would only
	// cost time.
	encs := []encoding{orig}
	if depth == 8 && (ctype == 2 || ctype == 6) {
		if pal, ok := paletted(orig.raw, w, h, channels, trns); ok {
			encs = []encoding{pal}
		}
	}

	// Rank every encoding and filtering at a fast level, then spend the
	// slow, strong level on the winner only: the ranking rarely changes
	// between levels, the cost does, tenfold.
	type trial struct {
		enc      int
		strategy int
		size     int
	}
	var trials []trial
	for i, e := range encs {
		for _, s := range strategies(e.ctype, e.depth) {
			trials = append(trials, trial{enc: i, strategy: s})
		}
	}
	// Small images run their trials in turn: each concurrent trial needs
	// its own compressor, a megabyte of state.
	workers := 1
	if len(orig.raw) > 8<<20 {
		workers = runtime.GOMAXPROCS(0)
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i := range trials {
		wg.Add(1)
		sem <- struct{}{}
		go func(t *trial) {
			defer func() { <-sem; wg.Done() }()
			e := encs[t.enc]
			t.size = deflatedSize(refilter(e.raw, h, e.rowLen, e.bpp, t.strategy), 6)
		}(&trials[i])
	}
	wg.Wait()
	best := trials[0]
	for _, t := range trials[1:] {
		if t.size < best.size {
			best = t
		}
	}
	e := encs[best.enc]
	filteredBest := refilter(e.raw, h, e.rowLen, e.bpp, best.strategy)
	// The strongest level costs up to a second per few megabytes on
	// repetitive rows; past strongLimit the fast level's result stands.
	level := zlib.BestCompression
	if len(e.raw) > strongLimit {
		level = 6
	}
	data := deflate(filteredBest, level)

	var b bytes.Buffer
	b.Write(pngSignature)
	wroteData := false
	for _, c := range chunks {
		switch {
		case c.typ == "IHDR":
			nh := append([]byte(nil), c.data...)
			nh[8], nh[9] = e.depth, e.ctype
			writeChunk(&b, "IHDR", nh)
		case c.typ == "IDAT":
			if wroteData {
				continue
			}
			if e.retyped {
				writeChunk(&b, "PLTE", e.plte)
				if e.trns != nil {
					writeChunk(&b, "tRNS", e.trns)
				}
			}
			writeChunk(&b, "IDAT", data)
			wroteData = true
		case droppedChunks[c.typ]:
		case e.retyped && (typeBoundChunks[c.typ] || c.typ == "PLTE"):
		default:
			writeChunk(&b, c.typ, c.data)
		}
	}
	if b.Len() >= len(in) {
		return nil, false
	}
	// The rewrite is lossless by construction; checking costs one inflate
	// and turns a bug into a skipped image instead of a changed one.
	check, ok := inflate(data, len(filteredBest))
	if !ok {
		return nil, false
	}
	got, ok := unfilter(check, h, e.rowLen, e.bpp)
	if !ok || !samePixels(got, e, orig, w, h, channels, trns) {
		return nil, false
	}
	return b.Bytes(), true
}

// paletted builds the indexed form of 8-bit RGB or RGBA rows when they hold
// at most 256 distinct colors. For RGB, trns names the transparent color.
// Entries with alpha come first so that tRNS can stop at the last one.
func paletted(raw []byte, w, h, channels int, trns []byte) (encoding, bool) {
	var key func(p []byte) uint32
	if channels == 4 {
		key = func(p []byte) uint32 { return uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3]) }
	} else {
		var tr, tg, tb int = -1, -1, -1
		if len(trns) == 6 {
			tr, tg, tb = int(binary.BigEndian.Uint16(trns)), int(binary.BigEndian.Uint16(trns[2:])), int(binary.BigEndian.Uint16(trns[4:]))
		}
		key = func(p []byte) uint32 {
			a := uint32(255)
			if int(p[0]) == tr && int(p[1]) == tg && int(p[2]) == tb {
				a = 0
			}
			return uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | a
		}
	}
	colors := map[uint32]int{}
	last, have := uint32(0), false
	for i := 0; i < len(raw); i += channels {
		k := key(raw[i:])
		if have && k == last {
			continue // runs of one color are the common case
		}
		last, have = k, true
		colors[k] = 0
		if len(colors) > 256 {
			return encoding{}, false
		}
	}
	list := make([]uint32, 0, len(colors))
	for c := range colors {
		list = append(list, c)
	}
	// Translucent entries first, then by value: deterministic, and tRNS
	// lists only the entries that need it.
	sort.Slice(list, func(i, j int) bool {
		ai, aj := list[i]&0xff == 0xff, list[j]&0xff == 0xff
		if ai != aj {
			return !ai
		}
		return list[i] < list[j]
	})
	var plte, trnsOut []byte
	for i, c := range list {
		colors[c] = i
		plte = append(plte, byte(c>>24), byte(c>>16), byte(c>>8))
		if c&0xff != 0xff {
			trnsOut = append(trnsOut, byte(c))
		}
	}
	depth := 8
	switch n := len(list); {
	case n <= 2:
		depth = 1
	case n <= 4:
		depth = 2
	case n <= 16:
		depth = 4
	}
	rowLen := (w*depth + 7) / 8
	out := make([]byte, h*rowLen)
	per := 8 / depth
	last, lastIdx := ^uint32(0), 0
	for y := range h {
		row := out[y*rowLen:]
		for x := range w {
			k := key(raw[(y*w+x)*channels:])
			if k != last {
				last, lastIdx = k, colors[k]
			}
			idx := lastIdx
			shift := uint(8 - depth*(x%per+1))
			row[x/per] |= byte(idx << shift)
		}
	}
	return encoding{ctype: 3, depth: byte(depth), raw: out, rowLen: rowLen, bpp: 1, plte: plte, trns: trnsOut, retyped: true}, true
}

// samePixels checks that the rows decoded from the new encoding give back
// the original samples: identical rows when the layout did not change,
// identical colors through the palette otherwise.
func samePixels(got []byte, e, orig encoding, w, h, channels int, trns []byte) bool {
	if !e.retyped {
		return bytes.Equal(got, orig.raw)
	}
	if !bytes.Equal(got, e.raw) {
		return false
	}
	per := 8 / int(e.depth)
	mask := byte(1<<e.depth - 1)
	for y := range h {
		for x := range w {
			idx := int(got[y*e.rowLen+x/per]>>uint(8-int(e.depth)*(x%per+1))) & int(mask)
			if 3*idx+2 >= len(e.plte) {
				return false
			}
			p := orig.raw[(y*w+x)*channels:]
			if e.plte[3*idx] != p[0] || e.plte[3*idx+1] != p[1] || e.plte[3*idx+2] != p[2] {
				return false
			}
			a, want := byte(255), byte(255)
			if idx < len(e.trns) {
				a = e.trns[idx]
			}
			switch {
			case channels == 4:
				want = p[3]
			case len(trns) == 6 && binary.BigEndian.Uint16(trns) == uint16(p[0]) &&
				binary.BigEndian.Uint16(trns[2:]) == uint16(p[1]) && binary.BigEndian.Uint16(trns[4:]) == uint16(p[2]):
				want = 0
			}
			if a != want {
				return false
			}
		}
	}
	return true
}

// WorkingSet estimates the memory OptimizePNG or OptimizeJPEG needs for
// an image, from its header alone: a few copies of the decoded rows. It
// returns 0 for an image they would refuse anyway.
func WorkingSet(img []byte) int {
	if bytes.HasPrefix(img, pngSignature) && len(img) >= 33 && string(img[12:16]) == "IHDR" {
		w, h := uint64(binary.BigEndian.Uint32(img[16:20])), uint64(binary.BigEndian.Uint32(img[20:24]))
		channels := uint64(map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}[img[25]])
		raw := (w*channels*uint64(img[24]) + 7) / 8 * h
		if raw == 0 || raw > maxRaw {
			return 0
		}
		return int(raw) * 3
	}
	if len(img) > 2 && img[0] == 0xFF && img[1] == 0xD8 {
		// The token stream, reserved at three 6-byte tokens per
		// compressed byte, and the rewritten scan.
		return len(img) * 20
	}
	return 0
}

// parsePNG splits a PNG into chunks, checking the signature, every CRC, the
// IHDR-first and IEND-last order, and that nothing trails IEND.
func parsePNG(in []byte) ([]chunk, bool) {
	if !bytes.HasPrefix(in, pngSignature) {
		return nil, false
	}
	var chunks []chunk
	for p := len(pngSignature); ; {
		if p+12 > len(in) {
			return nil, false
		}
		n := int(binary.BigEndian.Uint32(in[p:]))
		if n < 0 || n > len(in)-p-12 {
			return nil, false
		}
		typ := in[p+4 : p+8]
		data := in[p+8 : p+8+n]
		if crc32.ChecksumIEEE(in[p+4:p+8+n]) != binary.BigEndian.Uint32(in[p+8+n:]) {
			return nil, false
		}
		chunks = append(chunks, chunk{string(typ), data})
		p += 12 + n
		if string(typ) == "IEND" {
			if p != len(in) {
				return nil, false
			}
			break
		}
	}
	if chunks[0].typ != "IHDR" || len(chunks[0].data) != 13 {
		return nil, false
	}
	return chunks, true
}

func writeChunk(b *bytes.Buffer, typ string, data []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	b.Write(n[:])
	start := b.Len()
	b.WriteString(typ)
	b.Write(data)
	binary.BigEndian.PutUint32(n[:], crc32.ChecksumIEEE(b.Bytes()[start:]))
	b.Write(n[:])
}

// inflate decompresses a zlib stream that must hold exactly want bytes.
func inflate(z []byte, want int) ([]byte, bool) {
	r, err := zlib.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil, false
	}
	out := make([]byte, want)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, false
	}
	var extra [1]byte
	if n, _ := r.Read(extra[:]); n != 0 {
		return nil, false
	}
	return out, true
}

// writers keeps zlib compressors per level: each holds about a megabyte of
// state, too much to allocate per trial.
var writers = map[int]*sync.Pool{
	6:                    {New: func() any { w, _ := zlib.NewWriterLevel(io.Discard, 6); return w }},
	zlib.BestCompression: {New: func() any { w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestCompression); return w }},
}

func deflate(data []byte, level int) []byte {
	var b bytes.Buffer
	compress(&b, data, level)
	return b.Bytes()
}

// deflatedSize returns the compressed size without keeping the output.
func deflatedSize(data []byte, level int) int {
	var c counter
	compress(&c, data, level)
	return int(c)
}

func compress(dst io.Writer, data []byte, level int) {
	w := writers[level].Get().(*zlib.Writer)
	w.Reset(dst)
	w.Write(data)
	w.Close()
	w.Reset(io.Discard)
	writers[level].Put(w)
}

type counter int

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

// adaptive picks, row by row, the filter whose output has the smallest sum
// of absolute values, the heuristic the PNG specification suggests.
const adaptive = 5

// strategies lists the filterings worth trying. Palette and sub-byte
// images rarely gain from prediction: none or adaptive. On truecolor, the
// fixed up, average and Paeth filters never beat these three on the
// corpus, and each trial costs a compression.
func strategies(ctype, depth byte) []int {
	if ctype == 3 || depth < 8 {
		return []int{0, adaptive}
	}
	return []int{0, 1, adaptive}
}

// unfilter reverses the per-row PNG filters into raw rows, without the
// filter bytes.
func unfilter(f []byte, h, rowLen, bpp int) ([]byte, bool) {
	raw := make([]byte, h*rowLen)
	prev := make([]byte, rowLen)
	for y := range h {
		ft := f[y*(rowLen+1)]
		src := f[y*(rowLen+1)+1 : (y+1)*(rowLen+1)]
		cur := raw[y*rowLen : (y+1)*rowLen]
		switch ft {
		case 0:
			copy(cur, src)
		case 1:
			copy(cur[:bpp], src[:bpp])
			for i := bpp; i < rowLen; i++ {
				cur[i] = src[i] + cur[i-bpp]
			}
		case 2:
			for i := range rowLen {
				cur[i] = src[i] + prev[i]
			}
		case 3:
			for i := range min(bpp, rowLen) {
				cur[i] = src[i] + prev[i]/2
			}
			for i := bpp; i < rowLen; i++ {
				cur[i] = src[i] + byte((int(cur[i-bpp])+int(prev[i]))/2)
			}
		case 4:
			for i := range min(bpp, rowLen) {
				cur[i] = src[i] + prev[i]
			}
			for i := bpp; i < rowLen; i++ {
				cur[i] = src[i] + paeth(cur[i-bpp], prev[i], prev[i-bpp])
			}
		default:
			return nil, false
		}
		prev = cur
	}
	return raw, true
}

// refilter applies one filter to every row, or the adaptive choice.
func refilter(raw []byte, h, rowLen, bpp, strategy int) []byte {
	out := make([]byte, h*(rowLen+1))
	zero := make([]byte, rowLen)
	var trial [5][]byte
	if strategy == adaptive {
		for i := range trial {
			trial[i] = make([]byte, rowLen)
		}
	}
	for y := range h {
		cur := raw[y*rowLen : (y+1)*rowLen]
		prev := zero
		if y > 0 {
			prev = raw[(y-1)*rowLen : y*rowLen]
		}
		dst := out[y*(rowLen+1):]
		if strategy != adaptive {
			dst[0] = byte(strategy)
			filterRow(dst[1:rowLen+1], cur, prev, bpp, strategy)
			continue
		}
		bestSum, bestFt := -1, 0
		for ft := range 5 {
			filterRow(trial[ft], cur, prev, bpp, ft)
			sum := 0
			for _, v := range trial[ft] {
				sum += min(int(v), 256-int(v))
			}
			if bestSum < 0 || sum < bestSum {
				bestSum, bestFt = sum, ft
			}
		}
		dst[0] = byte(bestFt)
		copy(dst[1:rowLen+1], trial[bestFt])
	}
	return out
}

func filterRow(dst, cur, prev []byte, bpp, ft int) {
	n := min(bpp, len(cur))
	switch ft {
	case 0:
		copy(dst, cur)
	case 1:
		copy(dst[:n], cur[:n])
		for i := bpp; i < len(cur); i++ {
			dst[i] = cur[i] - cur[i-bpp]
		}
	case 2:
		for i := range cur {
			dst[i] = cur[i] - prev[i]
		}
	case 3:
		for i := range n {
			dst[i] = cur[i] - prev[i]/2
		}
		for i := bpp; i < len(cur); i++ {
			dst[i] = cur[i] - byte((int(cur[i-bpp])+int(prev[i]))/2)
		}
	case 4:
		for i := range n {
			dst[i] = cur[i] - prev[i]
		}
		for i := bpp; i < len(cur); i++ {
			dst[i] = cur[i] - paeth(cur[i-bpp], prev[i], prev[i-bpp])
		}
	}
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
