package path

import (
	"math"
	"strings"
)

// Options controls path-data optimization.
type Options struct {
	// Precision is the number of decimals kept; negative keeps exact values.
	Precision int

	// RemoveNoops enables dropping zero-length segments and empty subpaths,
	// and stands the direction-preserving protections down: tiny-segment
	// precision escalation and closing-vector re-basing guard stroke joins
	// and markers, which the flag's precondition rules out. Only safe when
	// the path cannot be stroked or carry markers; the caller decides from
	// document context.
	RemoveNoops bool

	// MergeCollinear enables folding runs of collinear line segments into
	// one. The fill and stroke are identical (same trace, same length for
	// dashes); only markers attach to the removed vertices, so the caller
	// enables this when the path cannot carry markers.
	MergeCollinear bool

	// RoundStroke stands the tiny-segment precision escalation down for
	// straight segments: the caller found round joins, round caps, no
	// dashes and no markers. Such a segment strokes as a rectangle and two
	// discs, which move with its endpoints whatever its direction. Curves
	// keep the escalation: renderers offset them along their normals,
	// which a tiny tight curve swings through whole pixels.
	RoundStroke bool

	// ThinStroke relaxes the tiny-segment precision escalation by one
	// decimal, for a direction error up to ~5% instead of ~0.5%: the
	// caller found a stroke thin against the rounding tolerance, whose
	// joins and ends a rotated tangent moves by width times angle, below
	// what the escalation guards against.
	ThinStroke bool

	// LooseRounding lets a number drop its last decimal when the shorter
	// value stays within 0.9 unit of that decimal of the exact one, as
	// svgo's strongRound does: up to about twice the half-unit error of
	// plain rounding. Commands whose precision was raised (tiny vectors,
	// closing endpoints, arcs) keep plain rounding.
	LooseRounding bool
}

// Optimize re-encodes a command list in its shortest safe form.
//
// Geometry is tracked in two spaces: exact (what the input meant) and
// emitted (what a consumer of the output computes). Every emitted delta is
// taken against the emitted point, so rounding error stays below half a unit
// of the last kept decimal and never accumulates.
//
// Rounding makes some encoding choices threshold-sensitive: a shorthand that
// was not eligible against the exact input can become eligible against the
// rounded output, so one run is not always a byte fixed point. The document
// pipeline reruns itself to a global fixed point, which absorbs that.
func Optimize(cs []Cmd, o Options) []byte {
	out, _ := run(cs, o, false)
	return out
}

// OptimizeEmitted additionally returns the command list the output denotes
// (exactly what Parse(output) would yield), sparing callers that iterate to
// a fixed point a re-parse per round.
func OptimizeEmitted(cs []Cmd, o Options) ([]byte, []Cmd) {
	return run(cs, o, true)
}

func run(cs []Cmd, o Options, collect bool) ([]byte, []Cmd) {
	prec := o.Precision
	if prec > 15 {
		prec = -1 // beyond float64 decimal resolution: exact is both safer and shorter
	}
	if o.MergeCollinear {
		// Straightening a chain moves its whole edge coherently — more
		// visible than pointwise rounding — so the tube is half the rounding
		// tolerance.
		//
		// Cubics on a common circle are not turned into arcs: Chrome draws
		// an arc as conics cut into quadratics within a quarter pixel, and
		// a cubic much closer, so the swap moved ring edges by a quarter
		// pixel (80 strong pixels on an Olympic logo) for 0.004 % of bytes.
		cs = mergeCollinear(cs, tolAt(prec)/2)
	}
	st := state{o: o, prec: prec, tol: tolAt(prec), collect: collect}
	// Pre-size the growth points: ~10 bytes per emitted command, one emitted
	// entry per input command. Halves total allocation churn on big paths.
	st.e.b = make([]byte, 0, len(cs)*10)
	if collect {
		st.emitted = make([]Cmd, 0, len(cs))
		st.arenaBlock = min(4096, len(cs)*3+8)
	}
	// The tracker runs one command ahead of the loop: only the next
	// command's incoming vector is ever needed.
	var vt vecTracker
	if len(cs) > 0 {
		vt.next(cs[0])
	}
	for i, c := range cs {
		// Removing or re-basing the command before a smooth curve would
		// change that curve's reflected control point.
		st.nextRefl = i+1 < len(cs) && isSmooth(cs[i+1].Op)
		st.nextClose = i+1 < len(cs) && (cs[i+1].Op|0x20) == 'z'
		st.nextLine = i+1 < len(cs) && strings.IndexByte("lhv", cs[i+1].Op|0x20) >= 0
		st.nextMove = i+1 == len(cs) || cs[i+1].Op|0x20 == 'm'
		st.nextCmd = Cmd{}
		if i+1 < len(cs) {
			st.nextCmd = cs[i+1]
		}
		st.nextVX, st.nextVY, st.nextVOK = 0, 0, false
		if i+1 < len(cs) {
			v := vt.next(cs[i+1])
			st.nextVX, st.nextVY, st.nextVOK = v.x, v.y, v.ok
		}
		st.command(c)
	}
	if st.pending && !o.RemoveNoops {
		st.flushPending()
	}
	return st.e.b, st.emitted
}

type inVec struct {
	x, y float64
	ok   bool
}

// vecTracker computes, command by command, the exact vector from a
// command's start point to its first geometric point (first control, or the
// endpoint for lines and arcs). The consumer derives that direction — a
// curve tangent, a join, an auto-oriented marker — from the EMITTED shared
// vertex, so it is corrupted by that vertex's rounding residual: the vertex
// must be emitted precisely enough for the residual to stay small against
// this vector.
type vecTracker struct{ x, y, sx, sy float64 }

// next returns c's incoming vector and advances the exact current point
// past c. Commands must be fed in order.
func (t *vecTracker) next(c Cmd) inVec {
	var out inVec
	rel := c.Op >= 'a'
	ox, oy := 0.0, 0.0
	if rel {
		ox, oy = t.x, t.y
	}
	switch c.Op | 0x20 {
	case 'm':
		t.x, t.y = ox+c.Args[0], oy+c.Args[1]
		t.sx, t.sy = t.x, t.y
	case 'z':
		t.x, t.y = t.sx, t.sy
	case 'l':
		out = inVec{ox + c.Args[0] - t.x, oy + c.Args[1] - t.y, true}
		t.x, t.y = ox+c.Args[0], oy+c.Args[1]
	case 'h':
		nx := c.Args[0]
		if rel {
			nx += t.x
		}
		out = inVec{nx - t.x, 0, true}
		t.x = nx
	case 'v':
		ny := c.Args[0]
		if rel {
			ny += t.y
		}
		out = inVec{0, ny - t.y, true}
		t.y = ny
	case 'c':
		out = inVec{ox + c.Args[0] - t.x, oy + c.Args[1] - t.y, true}
		t.x, t.y = ox+c.Args[4], oy+c.Args[5]
	case 's':
		// The first control is a reflection; the second edge is the
		// first vertex-anchored vector the consumer computes.
		out = inVec{ox + c.Args[0] - t.x, oy + c.Args[1] - t.y, true}
		t.x, t.y = ox+c.Args[2], oy+c.Args[3]
	case 'q':
		out = inVec{ox + c.Args[0] - t.x, oy + c.Args[1] - t.y, true}
		t.x, t.y = ox+c.Args[2], oy+c.Args[3]
	case 't':
		out = inVec{ox + c.Args[0] - t.x, oy + c.Args[1] - t.y, true}
		t.x, t.y = ox+c.Args[0], oy+c.Args[1]
	case 'a':
		out = inVec{ox + c.Args[5] - t.x, oy + c.Args[6] - t.y, true}
		t.x, t.y = ox+c.Args[5], oy+c.Args[6]
	}
	return out
}

func isSmooth(op byte) bool {
	l := op | 0x20
	return l == 's' || l == 't'
}

func tolAt(prec int) float64 {
	if prec < 0 {
		return 0
	}
	if prec > 15 {
		prec = 15
	}
	return 0.5 / pow10[prec]
}

// cand is one candidate encoding of a command, with the consumer-visible
// state it produces.
type cand struct {
	op         byte
	nargs      int8
	gi         [7]uint8 // per argument, 1-based index into state.nums; 0 = not shared
	args       [7]float64
	prec       int   // formatting precision for this candidate's numbers
	exactMask  uint8 // format arg i exactly regardless of precision
	endX, endY float64
	c2x, c2y   float64 // resulting cubic second control, absolute
	qcx, qcy   float64 // resulting quadratic control, absolute
}

type state struct {
	o    Options
	prec int
	tol  float64
	e    emitter

	implicit byte

	cx, cy float64 // exact current point
	sx, sy float64 // exact subpath start

	ecx, ecy   float64 // emitted current point
	esx, esy   float64 // emitted subpath start
	ec2x, ec2y float64 // emitted second control of the previous cubic
	eqcx, eqcy float64 // emitted control of the previous quadratic

	prevCubic, prevQuad bool

	nextVX, nextVY float64 // exact incoming vector of the next command
	nextVOK        bool

	pending    bool // moveto buffered until its subpath proves non-empty
	px, py     float64
	pendingMin int  // endpoint precision the buffered moveto must honor
	open       bool // something was drawn since the last moveto/closepath
	nextRefl   bool
	nextClose  bool
	nextLine   bool // the next command is a straight segment
	nextMove   bool // a moveto or the end of the path comes next
	nextCmd    Cmd  // the next input command; Op 0 at the end
	// absOnly restricts the next emitted command to its absolute forms:
	// the point closing a stroked subpath, which a consumer summing
	// relative offsets in float32 would land an ulp off the start.
	absOnly bool
	// The current and subpath start points as a float32 consumer holds
	// them, summing the emitted relative offsets in float32.
	x32, y32, sx32, sy32 float32

	collect    bool // record the emitted command list
	emitted    []Cmd
	argArena   []float64 // backing storage for emitted Args, allocated in blocks
	arenaBlock int       // next arena block size, input-proportional at first

	candBuf [8]cand // reused candidate storage: one live set at a time
	scratch [8][]byte

	// nums holds the current command's argument values, each rounded once
	// and shared by the candidates that carry it (see gnum). Reset by each
	// command right before it builds its candidates.
	nums [16]gnum
	nn   int
}

// num rounds v into the command's table and returns its 1-based index and
// the value its text denotes. A full table returns index 0: candidates then
// round that argument per use, as before the table existed.
func (st *state) num(v float64, prec int) (uint8, float64) {
	q, rk := roundOnce(v, prec)
	if st.nn == len(st.nums) {
		return 0, q
	}
	if st.o.LooseRounding && prec == st.prec && prec > 0 && !math.IsNaN(rk) {
		// The coarser value is a multiple of ten on the same grid, so every
		// later step (length, encoding, denoted value) stays on prec. The
		// 0.9 margin keeps values already on the grid where they are: their
		// distance to the coarser grid is a whole number of units.
		if q2, rk2 := roundOnce(v, prec-1); !math.IsNaN(rk2) && rk2*10 != rk && math.Abs(q2-v) < 1.8*tolAt(prec) {
			q, rk = q2, rk2*10
		}
	}
	st.nums[st.nn] = gnum{q: q, rk: rk}
	st.nn++
	return uint8(st.nn), q
}

func (st *state) arenaArgs(n int) []float64 {
	if len(st.argArena) < n {
		st.argArena = make([]float64, max(st.arenaBlock, n))
		// Double rather than jump to 4096: a short path that outgrows its
		// first block by one command would otherwise waste most of 32 KiB.
		st.arenaBlock = min(2*len(st.argArena), 4096)
	}
	out := st.argArena[:n:n]
	st.argArena = st.argArena[n:]
	return out
}

func (st *state) q(v float64) float64 { return quantize(v, st.prec) }

// dirPrec is localPrec for a fillable segment: direction preservation only
// matters when a stroke join or marker can amplify it, which the RemoveNoops
// precondition rules out. Arcs keep full escalation either way — there the
// vectors bound the center's position, which is fill-visible.
func (st *state) dirPrec(vecs ...float64) int {
	if st.o.RemoveNoops {
		return st.prec
	}
	return st.strokePrec(vecs...)
}

// strokePrec is localPrec with the slack a thin stroke allows.
func (st *state) strokePrec(vecs ...float64) int {
	if st.o.ThinStroke && st.prec >= 0 {
		return max(st.prec, localPrec(st.prec, vecs...)-1)
	}
	return localPrec(st.prec, vecs...)
}

// linePrec is dirPrec for a straight segment, which a round stroke draws
// the same whatever its direction.
func (st *state) linePrec(vx, vy float64) int {
	if st.o.RoundStroke {
		return st.prec
	}
	return st.dirPrec(vx, vy)
}

// gridPrec returns the fewest decimals, from prec up to 12, that write every
// value exactly up to float noise (12 when none does): the finest grid the
// values sit on.
func gridPrec(prec int, vals ...float64) int {
	out := prec
	for _, v := range vals {
		for out < 12 && math.Abs(quantize(v, out)-v) > 1e-12*max(1, math.Abs(v)) {
			out++
		}
	}
	return out
}

// localPrec picks the precision for one command from its direction vectors,
// given as flat (dx, dy) pairs: segment chords, control-polygon edges. A
// short vector's direction — which stroke joins and curve tangents amplify
// into whole visible pixels — is destroyed when the rounding error rivals
// the vector length, so the error is kept below ~0.5% of each vector. A
// vector of exact zero has no direction and imposes nothing.
func localPrec(prec int, vecs ...float64) int {
	if prec < 0 {
		return prec
	}
	out := prec
	for i := 0; i < len(vecs); i += 2 {
		m := max(math.Abs(vecs[i]), math.Abs(vecs[i+1]))
		if m == 0 || m >= 1 {
			continue
		}
		needed := 3 // ceil(-log10(m)) + 2 for m in [0.1, 1)
		for threshold := 0.1; m < threshold && needed < 12; threshold /= 10 {
			needed++
		}
		if needed > out {
			out = needed
		}
	}
	return min(out, 12)
}

// withinChordTube reports whether p lies within tolerance of segment [a, b],
// with its projection inside the segment. A curve whose control points
// satisfy this lies in the same tube (convex-hull property), so replacing it
// with the segment stays within the rounding tolerance. The tube is also
// capped at 1% of the chord length: a tiny curve can be genuinely curved
// well inside the absolute tolerance.
func withinChordTube(px, py, ax, ay, bx, by, tol float64) bool {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return px == ax && py == ay
	}
	t := ((px-ax)*dx + (py-ay)*dy) / l2
	if t < 0 || t > 1 {
		return false
	}
	if rel := 0.01 * math.Sqrt(l2); rel < tol {
		tol = rel
	}
	ex, ey := ax+t*dx-px, ay+t*dy-py
	return ex*ex+ey*ey <= tol*tol
}

// mergeCollinear folds runs of line segments whose intermediate vertices all
// lie inside the tolerance tube of the run's chord, walking forward
// monotonically. Geometry, stroke trace, and dash lengths are preserved;
// only the intermediate vertices disappear.
//
// Until the first fold, the input is returned as is: an untouched line and
// the absolute L the fold loop would rewrite it to denote the same point, and
// later rounds of the fixed point rarely fold anything.
func mergeCollinear(cs []Cmd, tol float64) []Cmd {
	var out []Cmd // nil until the first fold
	var cx, cy float64
	var spX, spY float64 // subpath start, for closepath
	var run lineRun
	inRun := false
	runStart := 0 // index in cs of the run's first segment

	var arena []float64 // shared backing for emitted Args: block allocations
	arenaBlock := 8     // most paths flush a handful of runs; big ones double up
	flush := func(endX, endY float64) {
		if out == nil {
			return
		}
		if len(arena) < 2 {
			arena = make([]float64, arenaBlock)
			arenaBlock = min(arenaBlock*4, 4096)
		}
		args := arena[:2:2]
		arena = arena[2:]
		args[0], args[1] = endX, endY
		out = append(out, Cmd{Op: 'L', Args: args})
	}
	endRun := func() {
		if inRun {
			flush(cx, cy)
			inRun = false
		}
	}

	for i, c := range cs {
		rel := c.Op >= 'a'
		var nx, ny float64
		isLine := false
		switch c.Op | 0x20 {
		case 'l':
			isLine = true
			nx, ny = c.Args[0], c.Args[1]
			if rel {
				nx, ny = cx+nx, cy+ny
			}
		case 'h':
			isLine = true
			nx, ny = c.Args[0], cy
			if rel {
				nx = cx + c.Args[0]
			}
		case 'v':
			isLine = true
			nx, ny = cx, c.Args[0]
			if rel {
				ny = cy + c.Args[0]
			}
		}
		if !isLine {
			endRun()
			if out != nil {
				out = append(out, c)
			}
			// Track the current point across non-line commands.
			switch c.Op | 0x20 {
			case 'm':
				if rel {
					cx, cy = cx+c.Args[0], cy+c.Args[1]
				} else {
					cx, cy = c.Args[0], c.Args[1]
				}
				spX, spY = cx, cy
			case 'z':
				cx, cy = spX, spY
			case 'c', 's', 'q', 't', 'a':
				n := len(c.Args)
				x, y := c.Args[n-2], c.Args[n-1]
				if rel {
					x, y = cx+x, cy+y
				}
				cx, cy = x, y
			}
			continue
		}
		if inRun && run.extend(cx, cy, nx, ny, tol) {
			if out == nil {
				out = make([]Cmd, 0, len(cs))
				out = append(out, cs[:runStart]...)
			}
			cx, cy = nx, ny
			continue
		}
		endRun()
		run.start(cx, cy)
		inRun = true
		runStart = i
		cx, cy = nx, ny
	}
	endRun()
	if out == nil {
		return cs
	}
	return out
}

// lineRun is a run of line segments being folded into one chord. A
// candidate end n extends the run when every intermediate vertex lies within
// tol of [start, n] and the vertices project onto that chord in order.
//
// Short runs, the common case, check every vertex directly. That is
// quadratic in the run length (a 100k-vertex polyline took 25 s), so once a
// run outgrows coneThreshold it switches to the set of chord directions that
// satisfy every constraint seen so far, one angular interval about the first
// segment's direction, which the same criterion expressed per vertex:
//
//   - a vertex p at distance r > tol from the start admits directions within
//     asin(tol/r) of p's own direction (its distance to the chord's line is
//     then at most tol); a vertex within tol of the start admits any;
//   - a segment from one vertex to the next admits the half-plane of
//     directions it projects positively onto: that is the monotone-order
//     rule, and it also pins every projection inside [0, 1].
//
// Intersecting intervals is O(1) per vertex, and within the half-plane of the
// first segment no interval wraps around, so a plain [lo, hi] suffices.
//
// The tube is also capped at 1% of the chord (see withinChordTube). While
// the chord is shorter than 100·tol that cap moves with every candidate, so
// such candidates always take the direct check.
type lineRun struct {
	sx, sy float64
	mids   [][2]float64

	cone   bool    // the interval below is built and maintained
	ref    float64 // direction of the first non-degenerate segment, in radians
	lo, hi float64 // admissible chord directions, relative to ref
	hasRef bool    // false while every vertex so far coincides with the start
}

// coneThreshold is the run length past which the direct check gives way to
// the angular interval: below it the handful of tube tests is cheaper than
// the trigonometry.
const coneThreshold = 32

// maxShortRun bounds the direct check on runs whose chord is still under the
// 1% cap: such a run spans less than 100·tol, so this only stops a
// pathological cloud of coincident vertices from going quadratic.
const maxShortRun = 256

func (r *lineRun) start(sx, sy float64) {
	r.sx, r.sy = sx, sy
	r.mids = r.mids[:0]
	r.cone = false
}

func (r *lineRun) extend(cx, cy, nx, ny, tol float64) bool {
	dx, dy := nx-r.sx, ny-r.sy
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return false
	}
	if l2 < 1e4*tol*tol {
		if len(r.mids) >= maxShortRun || !extendsRun(r.sx, r.sy, r.mids, cx, cy, nx, ny, tol) {
			return false
		}
		if r.cone {
			r.constrain(cx, cy, nx, ny, tol)
		}
		r.mids = append(r.mids, [2]float64{cx, cy})
		return true
	}
	if len(r.mids) < coneThreshold {
		if !extendsRun(r.sx, r.sy, r.mids, cx, cy, nx, ny, tol) {
			return false
		}
		r.mids = append(r.mids, [2]float64{cx, cy})
		return true
	}
	if !r.cone {
		r.build(cx, cy, tol)
	}
	lo, hi := r.lo, r.hi
	r.constrain(cx, cy, nx, ny, tol)
	if a := r.angleTo(nx, ny); a < r.lo || a > r.hi {
		r.lo, r.hi = lo, hi
		return false
	}
	r.mids = append(r.mids, [2]float64{cx, cy})
	return true
}

// build derives the interval from the vertices accepted so far: the start,
// the mids, and the current end c, which is not yet a mid but whose incoming
// segment was accepted.
func (r *lineRun) build(cx, cy, tol float64) {
	r.cone, r.hasRef = true, false
	px, py := r.sx, r.sy
	for _, m := range r.mids {
		r.segment(px, py, m[0], m[1])
		r.tube(m[0], m[1], tol)
		px, py = m[0], m[1]
	}
	r.segment(px, py, cx, cy)
}

// constrain adds what accepting n makes true: c becomes an inner vertex and
// [c, n] a walked segment.
func (r *lineRun) constrain(cx, cy, nx, ny, tol float64) {
	r.tube(cx, cy, tol)
	r.segment(cx, cy, nx, ny)
}

// segment restricts the interval to directions the segment [a, b] projects
// positively onto. The first segment of nonzero length orients the interval;
// a zero-length one constrains nothing.
func (r *lineRun) segment(ax, ay, bx, by float64) {
	dx, dy := bx-ax, by-ay
	if dx == 0 && dy == 0 {
		return
	}
	if !r.hasRef {
		r.ref = math.Atan2(dy, dx)
		r.lo, r.hi = -math.Pi/2, math.Pi/2
		r.hasRef = true
		return
	}
	c := r.angleTo(r.sx+dx, r.sy+dy)
	r.lo, r.hi = max(r.lo, c-math.Pi/2), min(r.hi, c+math.Pi/2)
}

// tube restricts the interval to chords passing within tol of vertex p.
func (r *lineRun) tube(px, py, tol float64) {
	ex, ey := px-r.sx, py-r.sy
	er := math.Sqrt(ex*ex + ey*ey)
	if er <= tol || !r.hasRef {
		// Within tol of the start, any direction passes; and without a
		// reference every vertex so far coincides with the start.
		return
	}
	c, a := r.angleTo(px, py), math.Asin(tol/er)
	r.lo, r.hi = max(r.lo, c-a), min(r.hi, c+a)
}

// angleTo returns the direction of (x, y) from the run start, relative to
// ref and normalized to (-π, π].
func (r *lineRun) angleTo(x, y float64) float64 {
	a := math.Atan2(y-r.sy, x-r.sx) - r.ref
	if a > math.Pi {
		a -= 2 * math.Pi
	} else if a <= -math.Pi {
		a += 2 * math.Pi
	}
	return a
}

// extendsRun checks that every intermediate vertex (mids plus the current
// endpoint) sits inside the tube of [start, candidate] with monotonically
// increasing projection: no doubling back, no pivoted tube escaping.
func extendsRun(sx, sy float64, mids [][2]float64, cx, cy, nx, ny, tol float64) bool {
	dx, dy := nx-sx, ny-sy
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return false
	}
	prevT := 0.0
	check := func(px, py float64) bool {
		if !withinChordTube(px, py, sx, sy, nx, ny, tol) {
			return false
		}
		t := ((px-sx)*dx + (py-sy)*dy) / l2
		if t < prevT {
			return false
		}
		prevT = t
		return true
	}
	for _, m := range mids {
		if !check(m[0], m[1]) {
			return false
		}
	}
	return check(cx, cy)
}

// endpoint is where a command must land in emitted space.
type endpoint struct {
	x, y    float64
	minPrec int // lower bound on the command's emission precision
}

// withMin raises a command precision to the endpoint's floor. Exact mode
// (negative) already keeps everything and stays as is.
func (et endpoint) withMin(lp int) int {
	if lp < 0 {
		return lp
	}
	return max(lp, et.minPrec)
}

// endpointFor handles the last point before a closepath. The close segment's
// direction is the tiny vector from that point back to the subpath start;
// independent rounding of its two ends redirects it freely, and stroke joins
// amplify that into visibly different corners (a miter spike appearing or
// vanishing). When the closing vector is small enough for that to matter,
// the endpoint aims at emittedStart - exactClosingVector and the command is
// forced to the precision at which rounding error stays below ~0.5% of the
// closing vector — exact emission would spend tens of bytes per number on
// the same direction guarantee.
// lookaheadPrec is the endpoint precision the next command's first vector
// demands. It only engages for genuinely tiny vectors: beyond ~0.05 units
// the residual's direction error is under a degree, which no join, marker
// or dash renders at the tolerances the gate measures.
func (st *state) lookaheadPrec() int {
	if !st.nextVOK || st.o.RemoveNoops || st.o.RoundStroke && st.nextLine {
		return -1
	}
	if m := max(math.Abs(st.nextVX), math.Abs(st.nextVY)); m == 0 || m >= 0.05 {
		return -1
	}
	return st.strokePrec(st.nextVX, st.nextVY)
}

func (st *state) endpointFor(x, y float64) endpoint {
	// A segment whose exact endpoint is the exact current point is a stall:
	// re-basing it onto the exact target would give it the length of the
	// rounding residue and a direction stroked joins render. Pin it to the
	// emitted point; the residue does not accumulate (it stays the current
	// point's own).
	if x == st.cx && y == st.cy && !st.o.RemoveNoops {
		return endpoint{x: st.ecx, y: st.ecy}
	}
	// The next command's first direction is computed from this endpoint as
	// emitted: keep the rounding residual small against that vector, or a
	// tiny tangent (huge stroke joins, auto-oriented markers) rotates.
	nextMin := st.lookaheadPrec()
	// The closing vector only shows through the stroke's join; a fill
	// closes to the start point wherever the endpoint rounds to.
	if !st.nextClose || st.pending || st.o.RemoveNoops {
		return endpoint{x: x, y: y, minPrec: nextMin}
	}
	gx, gy := st.sx-x, st.sy-y
	// Relative input returns to its start through a float sum: a residue at
	// the scale of float noise, or under float32 resolution, is a closed
	// subpath, not a closing vector whose direction would need twelve
	// decimals.
	if noise := closeNoise(x, y); gx == 0 && gy == 0 ||
		st.prec >= 0 && math.Abs(gx) <= noise && math.Abs(gy) <= noise {
		// A perfectly closed subpath: land exactly on the emitted start.
		// Both ends already sit on a decimal grid, so the finer of their
		// grids reproduces the start digit for digit; the controls of a
		// closing curve then keep the command's own precision.
		// Chrome sums relative offsets in float32: a relative closing
		// command can stop an ulp off the start, and the stroke draws that
		// stray closing segment's joins as spikes. choose keeps only the
		// forms whose float32 end is the start (an absolute one parses to
		// the same float when the start was absolute).
		st.absOnly = st.prec >= 0
		return endpoint{x: st.esx, y: st.esy, minPrec: max(nextMin, gridPrec(st.prec, st.esx, st.esy, st.ecx, st.ecy))}
	}
	if math.Abs(gx) <= 20*st.tol && math.Abs(gy) <= 20*st.tol {
		return endpoint{x: st.esx - gx, y: st.esy - gy, minPrec: max(nextMin, localPrec(st.prec, gx, gy))}
	}
	return endpoint{x: x, y: y, minPrec: nextMin}
}

// closeNoise is the distance under which a point before a close counts as
// the subpath start: float noise from summing relative input, or a gap
// float32 cannot hold. Chrome sums path data in float32, so a gap of a few
// units in the last place (4e-5 at x≈743) comes out pointing anywhere,
// and the stroke join it feeds drew a spike; stretched to a visible
// length instead, the renderer draws a segment the input never showed.
func closeNoise(x, y float64) float64 {
	m := max(math.Abs(x), math.Abs(y))
	f := float32(m)
	ulp := float64(math.Nextafter32(f, math.MaxFloat32) - f)
	return max(1e-12*max(1, m), 8*ulp)
}

func (st *state) command(c Cmd) {
	rel := c.Op >= 'a'
	ax := func(i int) float64 {
		if rel {
			return st.cx + c.Args[i]
		}
		return c.Args[i]
	}
	ay := func(i int) float64 {
		if rel {
			return st.cy + c.Args[i]
		}
		return c.Args[i]
	}
	// With rounding on, the last point before a close that returns to the
	// subpath start through a float sum is the start. Snapping it, and any control on it,
	// here keeps every later comparison (closing endpoint, degenerate
	// handles) identical whether the input was relative or absolute: the
	// pipeline's fixed point depends on the same choice on both forms.
	snap := func(p []float64) {
		n := len(p)
		ex, ey := p[n-2], p[n-1]
		if !st.nextClose || st.o.RemoveNoops || st.prec < 0 || ex == st.sx && ey == st.sy {
			return
		}
		if noise := closeNoise(ex, ey); math.Abs(st.sx-ex) > noise || math.Abs(st.sy-ey) > noise {
			return
		}
		for i := 0; i < n; i += 2 {
			if p[i] == ex && p[i+1] == ey {
				p[i], p[i+1] = st.sx, st.sy
			}
		}
	}
	switch c.Op | 0x20 {
	case 'm':
		x, y := ax(0), ay(1)
		if st.pending && !st.o.RemoveNoops {
			st.flushPending()
		}
		// With removal enabled, a still-buffered moveto is an empty subpath:
		// the new one simply replaces it.
		st.pending, st.px, st.py = true, x, y
		// The command after this moveto derives its first direction from
		// the moveto's emitted point: same lookahead as endpointFor.
		st.pendingMin = st.lookaheadPrec()
		st.cx, st.cy, st.sx, st.sy = x, y, x, y
		st.prevCubic, st.prevQuad = false, false
		st.open = false
	case 'z':
		st.closePath()
	case 'l':
		p := [2]float64{ax(0), ay(1)}
		snap(p[:])
		st.lineTo(p[0], p[1])
	case 'h':
		if rel {
			st.lineTo(st.cx+c.Args[0], st.cy)
		} else {
			st.lineTo(c.Args[0], st.cy)
		}
	case 'v':
		if rel {
			st.lineTo(st.cx, st.cy+c.Args[0])
		} else {
			st.lineTo(st.cx, c.Args[0])
		}
	case 'c':
		p := [6]float64{ax(0), ay(1), ax(2), ay(3), ax(4), ay(5)}
		snap(p[:])
		st.cubicTo(p[0], p[1], p[2], p[3], p[4], p[5], false)
	case 's':
		p := [4]float64{ax(0), ay(1), ax(2), ay(3)}
		snap(p[:])
		st.cubicTo(0, 0, p[0], p[1], p[2], p[3], true)
	case 'q':
		p := [4]float64{ax(0), ay(1), ax(2), ay(3)}
		snap(p[:])
		st.quadTo(p[0], p[1], p[2], p[3], false)
	case 't':
		p := [2]float64{ax(0), ay(1)}
		snap(p[:])
		st.quadTo(0, 0, p[0], p[1], true)
	case 'a':
		p := [2]float64{ax(5), ay(6)}
		snap(p[:])
		st.arcTo(c.Args[0], c.Args[1], c.Args[2], c.Args[3], c.Args[4], p[0], p[1])
	}
}

func (st *state) closePath() {
	if st.pending {
		if st.o.RemoveNoops && !st.nextRefl {
			// Empty subpath: drop the close, keep the buffered moveto. The
			// current point returns to the subpath start either way.
			st.cx, st.cy = st.sx, st.sy
			return
		}
		st.flushPending()
	} else if !st.open && st.o.RemoveNoops && !st.nextRefl {
		// Duplicate close of an already-closed subpath.
		st.cx, st.cy = st.sx, st.sy
		return
	} else if st.o.RemoveNoops && st.nextMove && st.closeIsSpare() {
		// A fill closes every subpath itself: the close only moves the
		// current point back to the start, which no later command needs
		// when the next moveto is as short from the end.
		st.cx, st.cy = st.sx, st.sy
		st.open = false
		return
	}
	st.choose(append(st.candBuf[:0], cand{op: 'z', endX: st.esx, endY: st.esy}))
	st.cx, st.cy = st.sx, st.sy
	st.prevCubic, st.prevQuad = false, false
	st.open = false
}

// closeIsSpare reports whether dropping the close of a filled subpath costs
// nothing: the path ends, the subpath already ends on its start, or the
// next moveto written from the end is no longer than z plus the moveto
// written from the start.
func (st *state) closeIsSpare() bool {
	if st.nextCmd.Op == 0 || st.ecx == st.esx && st.ecy == st.esy {
		return true
	}
	if st.prec < 0 || len(st.nextCmd.Args) < 2 {
		return false
	}
	x, y := st.nextCmd.Args[0], st.nextCmd.Args[1]
	if st.nextCmd.Op == 'm' {
		// Relative to the input's current point, which the close returns
		// to the subpath start.
		x, y = st.sx+x, st.sy+y
	}
	moveLen := func(bx, by float64) int {
		abs := pairLen(st.q(x), st.q(y), st.prec)
		return min(abs, pairLen(st.q(x)-bx, st.q(y)-by, st.prec))
	}
	return moveLen(st.ecx, st.ecy) <= 1+moveLen(st.esx, st.esy)
}

// pairLen estimates the text length of a coordinate pair.
func pairLen(a, b float64, prec int) int {
	var buf [64]byte
	n := len(formatNumber(buf[:0], a, prec)) + len(formatNumber(buf[:0], b, prec))
	if b >= 0 {
		n++ // a separator unless the sign provides one
	}
	return n
}

// refCur returns the point the consumer would be at before the next emitted
// command, accounting for a buffered moveto.
func (st *state) refCur() (float64, float64) {
	if st.pending {
		return st.q(st.px), st.q(st.py)
	}
	return st.ecx, st.ecy
}

// dropNoop drops a command whose every consumer-visible point collapses onto
// the current point. pts are the absolute exact points of the command.
func (st *state) dropNoop(endX, endY float64, pts ...float64) bool {
	if !st.o.RemoveNoops || st.nextRefl {
		return false
	}
	rx, ry := st.refCur()
	for i := 0; i+1 < len(pts); i += 2 {
		if math.Abs(st.q(pts[i])-rx) > st.tol || math.Abs(st.q(pts[i+1])-ry) > st.tol {
			return false
		}
	}
	if math.Abs(st.q(endX)-rx) > st.tol || math.Abs(st.q(endY)-ry) > st.tol {
		return false
	}
	// Only the exact point advances: nothing was emitted, so the smooth-
	// reflection state still describes the last command the consumer will
	// actually see. Clearing it here made a later curve eligible for s/S
	// against the wrong reflection base.
	st.cx, st.cy = endX, endY
	return true
}

func (st *state) lineTo(x, y float64) {
	if st.dropNoop(x, y) {
		return
	}
	st.flushPending()
	et := st.endpointFor(x, y)
	lp := et.withMin(st.linePrec(et.x-st.ecx, et.y-st.ecy))
	tl := tolAt(lp)
	if st.o.RemoveNoops && st.nextMove && !st.nextRefl && st.open &&
		math.Abs(st.esx-x) <= tl && math.Abs(st.esy-y) <= tl {
		// A fill closes the subpath with this very segment: z draws it in
		// one byte, from the emitted start, within the rounding budget, and
		// the implicit close draws it in none when the current point is
		// not needed back at the start.
		if !st.closeIsSpare() {
			st.choose(append(st.candBuf[:0], cand{op: 'z', endX: st.esx, endY: st.esy}))
		}
		st.cx, st.cy = x, y
		st.prevCubic, st.prevQuad = false, false
		st.open = false
		return
	}
	st.nn = 0
	ix, qx := st.num(et.x, lp)
	iy, qy := st.num(et.y, lp)
	idx, qdx := st.num(et.x-st.ecx, lp)
	idy, qdy := st.num(et.y-st.ecy, lp)
	cs := st.candBuf[:0]
	// Eligibility compares quantized values: the second run sees the rounded
	// output, so deciding on exact inputs would flip choices between runs
	// and break idempotence. The tolerance is the local one: freezing the
	// off-axis coordinate must not bend a short segment's direction.
	hOK := math.Abs(qy-st.ecy) <= tl || qdy == 0
	vOK := math.Abs(qx-st.ecx) <= tl || qdx == 0
	if hOK {
		cs = append(cs,
			cand{op: 'h', prec: lp, nargs: 1, gi: [7]uint8{idx}, args: [7]float64{et.x - st.ecx},
				endX: qdx + st.ecx, endY: st.ecy},
			cand{op: 'H', prec: lp, nargs: 1, gi: [7]uint8{ix}, args: [7]float64{et.x},
				endX: qx, endY: st.ecy})
	}
	if vOK {
		cs = append(cs,
			cand{op: 'v', prec: lp, nargs: 1, gi: [7]uint8{idy}, args: [7]float64{et.y - st.ecy},
				endX: st.ecx, endY: qdy + st.ecy},
			cand{op: 'V', prec: lp, nargs: 1, gi: [7]uint8{iy}, args: [7]float64{et.y},
				endX: st.ecx, endY: qy})
	}
	cs = append(cs,
		cand{op: 'l', prec: lp, nargs: 2, gi: [7]uint8{idx, idy}, args: [7]float64{et.x - st.ecx, et.y - st.ecy},
			endX: st.ecx + qdx, endY: st.ecy + qdy},
		cand{op: 'L', prec: lp, nargs: 2, gi: [7]uint8{ix, iy}, args: [7]float64{et.x, et.y},
			endX: qx, endY: qy})
	st.choose(cs)
	st.cx, st.cy = x, y
	st.prevCubic, st.prevQuad = false, false
	st.open = true
}

// reflC returns the control point a smooth cubic would inherit here.
func (st *state) reflC() (float64, float64) {
	if st.prevCubic {
		return 2*st.ecx - st.ec2x, 2*st.ecy - st.ec2y
	}
	// No previous cubic: the consumer reflects onto its current point,
	// which a still-buffered moveto is about to move.
	return st.refCur()
}

// absExact reports whether the emitted current point, written absolutely at
// prec, parses to the very point both a float64 consumer and a float32 one
// (Chrome) reached by summing the emitted relative offsets.
func (st *state) absExact(prec int) bool {
	qx, qy := quantize(st.ecx, prec), quantize(st.ecy, prec)
	return qx == st.ecx && qy == st.ecy && float32(qx) == st.x32 && float32(qy) == st.y32
}

func (st *state) cubicTo(c1x, c1y, c2x, c2y, x, y float64, isSmoothIn bool) {
	if isSmoothIn {
		// The input gave no explicit first control; the consumer derives it.
		c1x, c1y = st.reflC()
	}
	if st.dropNoop(x, y, c1x, c1y, c2x, c2y) {
		return
	}
	// A curve whose control points sit inside the tolerance tube of its
	// chord is the segment, to within the same error budget as rounding —
	// unless a smooth follower needs the control point that would vanish,
	// or an endpoint handle is degenerate on a possibly stroked path: a
	// control on its anchor makes the endpoint tangent vanish, which
	// renderers join differently than the line's sharp angle (a miter at
	// full stroke width where the input drew none). Even a curve whose
	// controls all sit on its anchors stays: resvg and Chrome stroke it a
	// little off the line, and orient a marker at its end differently.
	degenerateHandle := (c1x == st.cx && c1y == st.cy) || (c2x == x && c2y == y)
	if !st.nextRefl && (st.o.RemoveNoops || !degenerateHandle) &&
		withinChordTube(c1x, c1y, st.cx, st.cy, x, y, st.tol) &&
		withinChordTube(c2x, c2y, st.cx, st.cy, x, y, st.tol) {
		st.lineTo(x, y)
		return
	}
	st.flushPending()
	et := st.endpointFor(x, y)
	// A control within rounding tolerance of an anchor is a handle of that
	// anchor: it follows the anchor as emitted, at its exact offset. Left at
	// its absolute position, it takes the anchor's rounding residue for a
	// tangent, which Cairo (librsvg) strokes and miters along however short,
	// where Skia and tiny-skia ignore a vector under an epsilon. A control
	// exactly on its anchor stays exactly on it: no direction.
	// handleOf names the anchor p is a handle of: 's' (start), 'e' (end)
	// or 0 (neither). When both are within tolerance (a tiny curve), the
	// nearer wins, so a control exactly on one anchor stays on it.
	handleOf := func(px, py float64) byte {
		ds := max(math.Abs(px-st.cx), math.Abs(py-st.cy))
		de := max(math.Abs(px-x), math.Abs(py-y))
		switch {
		case ds > st.tol && de > st.tol:
			return 0
		case ds <= de:
			return 's'
		}
		return 'e'
	}
	c1relX, c1relY, c1absX, c1absY := c1x-st.ecx, c1y-st.ecy, c1x, c1y
	var c1Start, c1End, c1Zero bool
	c1Of := byte(0)
	if !isSmoothIn {
		c1Of = handleOf(c1x, c1y)
	}
	if isSmoothIn {
		rx, ry := st.reflC()
		c1Start = rx == st.ecx && ry == st.ecy
		c1Zero = c1Start
	} else if c1Of == 's' {
		c1Start = true
		c1relX, c1relY = c1x-st.cx, c1y-st.cy
		c1absX, c1absY = st.ecx+c1relX, st.ecy+c1relY
		c1Zero = c1relX == 0 && c1relY == 0
	} else if c1Of == 'e' {
		c1End = true
		c1absX, c1absY = et.x+(c1x-x), et.y+(c1y-y)
		c1relX, c1relY = c1absX-st.ecx, c1absY-st.ecy
	}
	c2relX, c2relY, c2absX, c2absY := c2x-st.ecx, c2y-st.ecy, c2x, c2y
	var c2Zero bool
	c2Of := handleOf(c2x, c2y)
	if c2Of == 'e' {
		c2absX, c2absY = et.x+(c2x-x), et.y+(c2y-y)
		c2relX, c2relY = c2absX-st.ecx, c2absY-st.ecy
	} else if c2Of == 's' {
		// A second control on the START anchor carries the outgoing tangent
		// of a doubly degenerate curve; keeping its absolute position while
		// the anchor rounds would leave it BEHIND the new anchor and flip
		// that tangent (a stroked miter renders the flip).
		c2relX, c2relY = c2x-st.cx, c2y-st.cy
		c2absX, c2absY = st.ecx+c2relX, st.ecy+c2relY
		c2Zero = c2relX == 0 && c2relY == 0
	}
	// The vectors are taken before the absolute forms may move c2 below:
	// both placements draw the same chord.
	lp := et.withMin(st.dirPrec(
		c1relX, c1relY, // start tangent (zero when pinned: no direction)
		c2absX-c1absX, c2absY-c1absY, // control-polygon edge
		et.x-c2absX, et.y-c2absY, // end tangent
		et.x-st.ecx, et.y-st.ecy)) // chord
	absC2Zero := c2Zero
	if c1Zero && c2Zero && !st.nextRefl {
		// Both controls on the start: the curve is its chord, and so is the
		// curve with the second control on the end. The relative forms
		// write the start as an exact "0 0"; the absolute ones take the end,
		// whose own digits carry it exactly. A smooth follower would reflect
		// the moved control, hence the guard.
		c2absX, c2absY, absC2Zero = et.x, et.y, false
	}
	ql := func(v float64) float64 { return quantize(v, lp) }
	tl := tolAt(lp)
	smoothOK := isSmoothIn
	if !smoothOK && !c1End {
		// A reflection landing near a short handle gives it the
		// reflection's residue for a direction: only an exact one keeps it.
		// A handle of the end anchor would need the reflection to hit it as
		// the consumer sums it: never relied on.
		rx, ry := st.reflC()
		if c1Start {
			smoothOK = rx == c1absX && ry == c1absY
		} else {
			smoothOK = math.Abs(ql(c1x)-rx) <= tl && math.Abs(ql(c1y)-ry) <= tl
		}
	}
	// An absolute control on the start anchor is the start only if its
	// digits parse to the point the consumer reached by summing relative
	// offsets; otherwise the parse gap becomes the tangent.
	exact := st.absExact(lp)
	absSOK := !absC2Zero || exact
	absCOK := absSOK && (!c1Zero || isSmoothIn || exact)
	st.nn = 0
	ix, qx := st.num(et.x, lp)
	iy, qy := st.num(et.y, lp)
	idx, qdx := st.num(et.x-st.ecx, lp)
	idy, qdy := st.num(et.y-st.ecy, lp)
	i2rx, q2rx := st.num(c2relX, lp)
	i2ry, q2ry := st.num(c2relY, lp)
	i2ax, q2ax := st.num(c2absX, lp)
	i2ay, q2ay := st.num(c2absY, lp)
	cs := st.candBuf[:0]
	if smoothOK {
		cs = append(cs,
			cand{op: 's', prec: lp, nargs: 4, gi: [7]uint8{i2rx, i2ry, idx, idy},
				args: [7]float64{c2relX, c2relY, et.x - st.ecx, et.y - st.ecy},
				endX: st.ecx + qdx, endY: st.ecy + qdy,
				c2x: st.ecx + q2rx, c2y: st.ecy + q2ry})
		if absSOK {
			cs = append(cs,
				cand{op: 'S', prec: lp, nargs: 4, gi: [7]uint8{i2ax, i2ay, ix, iy},
					args: [7]float64{c2absX, c2absY, et.x, et.y},
					endX: qx, endY: qy, c2x: q2ax, c2y: q2ay})
		}
	}
	if !isSmoothIn {
		i1rx, _ := st.num(c1relX, lp)
		i1ry, _ := st.num(c1relY, lp)
		i1ax, _ := st.num(c1absX, lp)
		i1ay, _ := st.num(c1absY, lp)
		cs = append(cs,
			cand{op: 'c', prec: lp, nargs: 6, gi: [7]uint8{i1rx, i1ry, i2rx, i2ry, idx, idy},
				args: [7]float64{c1relX, c1relY, c2relX, c2relY, et.x - st.ecx, et.y - st.ecy},
				endX: st.ecx + qdx, endY: st.ecy + qdy,
				c2x: st.ecx + q2rx, c2y: st.ecy + q2ry})
		if absCOK {
			cs = append(cs,
				cand{op: 'C', prec: lp, nargs: 6, gi: [7]uint8{i1ax, i1ay, i2ax, i2ay, ix, iy},
					args: [7]float64{c1absX, c1absY, c2absX, c2absY, et.x, et.y},
					endX: qx, endY: qy, c2x: q2ax, c2y: q2ay})
		}
	}
	win := st.choose(cs)
	st.cx, st.cy = x, y
	st.open = true
	st.ec2x, st.ec2y = win.c2x, win.c2y
	st.prevCubic, st.prevQuad = true, false
}

func (st *state) quadTo(qx, qy, x, y float64, isSmoothIn bool) {
	// The control the consumer would derive for a smooth quadratic here.
	// With a moveto still buffered, the consumer's point is the moveto's
	// target — not the pre-moveto position, whose coincidence with the
	// control would wrongly qualify a t/T that renders as a line.
	rx, ry := st.refCur()
	if st.prevQuad {
		rx, ry = 2*st.ecx-st.eqcx, 2*st.ecy-st.eqcy
	}
	if isSmoothIn {
		qx, qy = rx, ry
	}
	if st.dropNoop(x, y, qx, qy) {
		return
	}
	// Same degenerate-handle rule as cubicTo: a control on either anchor
	// zeroes that endpoint tangent, which a stroked join renders.
	qDegenerate := (qx == st.cx && qy == st.cy) || (qx == x && qy == y)
	if !st.nextRefl && (st.o.RemoveNoops || !qDegenerate) &&
		withinChordTube(qx, qy, st.cx, st.cy, x, y, st.tol) {
		st.lineTo(x, y)
		return
	}
	st.flushPending()
	et := st.endpointFor(x, y)
	// Same degenerate-handle pin as cubicTo: a control on its anchor means
	// "no tangent", and the rebasing residue must not give it one.
	qrelX, qrelY, qabsX, qabsY := qx-st.ecx, qy-st.ecy, qx, qy
	if !isSmoothIn && qx == st.cx && qy == st.cy {
		qrelX, qrelY, qabsX, qabsY = 0, 0, st.ecx, st.ecy
	} else if qx == x && qy == y {
		qrelX, qrelY = et.x-st.ecx, et.y-st.ecy
		qabsX, qabsY = et.x, et.y
	}
	lp := et.withMin(st.dirPrec(
		qrelX, qrelY, // start tangent (zero when pinned: no direction)
		et.x-qx, et.y-qy, // end tangent
		et.x-st.ecx, et.y-st.ecy)) // chord
	ql := func(v float64) float64 { return quantize(v, lp) }
	tl := tolAt(lp)
	smoothOK := isSmoothIn || (math.Abs(ql(qx)-rx) <= tl && math.Abs(ql(qy)-ry) <= tl)
	cs := st.candBuf[:0]
	if smoothOK {
		cs = append(cs,
			cand{op: 't', prec: lp, nargs: 2, args: [7]float64{et.x - st.ecx, et.y - st.ecy},
				endX: st.ecx + ql(et.x-st.ecx), endY: st.ecy + ql(et.y-st.ecy), qcx: rx, qcy: ry},
			cand{op: 'T', prec: lp, nargs: 2, args: [7]float64{et.x, et.y},
				endX: ql(et.x), endY: ql(et.y), qcx: rx, qcy: ry})
	}
	if !isSmoothIn {
		cs = append(cs,
			cand{op: 'q', prec: lp,
				nargs: 4, args: [7]float64{qrelX, qrelY, et.x - st.ecx, et.y - st.ecy},
				endX: st.ecx + ql(et.x-st.ecx), endY: st.ecy + ql(et.y-st.ecy),
				qcx: st.ecx + ql(qrelX), qcy: st.ecy + ql(qrelY)},
			cand{op: 'Q', prec: lp, nargs: 4, args: [7]float64{qabsX, qabsY, et.x, et.y},
				endX: ql(et.x), endY: ql(et.y), qcx: ql(qabsX), qcy: ql(qabsY)})
	}
	win := st.choose(cs)
	st.eqcx, st.eqcy = win.qcx, win.qcy
	st.cx, st.cy = x, y
	st.prevCubic, st.prevQuad = false, true
	st.open = true
}

// arcMargin measures how far an arc is from the degenerate half-turn where
// the chord equals the diameter. There the arc's center goes as the square
// root of that distance, so rounding error in the chord or radii is hugely
// amplified; the emission precision must scale with the margin.
func arcMargin(rx, ry, rotDeg, dx, dy float64) float64 {
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx == 0 || ry == 0 {
		return math.Inf(1) // renders as a straight line; nothing to protect
	}
	phi := rotDeg * math.Pi / 180
	c, s := math.Cos(phi), math.Sin(phi)
	x1 := (c*dx + s*dy) / 2
	y1 := (-s*dx + c*dy) / 2
	lam := (x1/rx)*(x1/rx) + (y1/ry)*(y1/ry)
	return math.Abs(1-math.Sqrt(lam)) * min(rx, ry)
}

func (st *state) arcTo(rx, ry, rot, laf, sf, x, y float64) {
	// An arc whose emitted endpoints coincide is omitted by consumers, so
	// dropping it changes nothing they render.
	if st.dropNoop(x, y) {
		return
	}
	st.flushPending()
	// Near the degenerate half-turn the center's distance from the chord
	// goes as the square root of the margin: any change to the chord —
	// even rounding either endpoint independently — moves the arc without
	// bound. Only reproducing the exact input chord keeps the figure, so
	// the endpoint is re-based on the emitted start and the chord is
	// emitted verbatim (quantized beyond float noise).
	// The other ill-conditioned pole is the nearly closed large arc: the
	// centre sits ~r from the chord midpoint along its normal, so an error
	// δ in a chord of length l rotates the whole figure by δ·r/l — at
	// l ≪ r, hundreds of times the rounding tolerance. The re-based chord
	// already carries the start point's residue, so no endpoint precision
	// fixes it; only the exact chord vector does (the figure then merely
	// translates by the residue instead of rotating).
	nearlyClosed := laf != 0 && 3*math.Hypot(x-st.cx, y-st.cy) < min(math.Abs(rx), math.Abs(ry))
	if cvx, cvy := x-st.cx, y-st.cy; st.tol > 0 &&
		(arcMargin(rx, ry, rot, cvx, cvy) <= 20*st.tol || nearlyClosed) {
		cvx, cvy = quantize(cvx, 12), quantize(cvy, 12)
		st.choose(append(st.candBuf[:0], cand{op: 'a', prec: 12,
			nargs: 7, args: [7]float64{rx, ry, rot, laf, sf, cvx, cvy},
			endX: st.ecx + cvx, endY: st.ecy + cvy}))
		st.cx, st.cy = x, y
		st.prevCubic, st.prevQuad = false, false
		st.open = true
		return
	}
	et := st.endpointFor(x, y)
	lp := et.withMin(localPrec(st.prec, et.x-st.ecx, et.y-st.ecy, rx, ry,
		arcMargin(rx, ry, rot, et.x-st.ecx, et.y-st.ecy), 0))
	ql := func(v float64) float64 { return quantize(v, lp) }
	// Radii that round to zero would turn the arc into a straight line;
	// consumers scale small radii up instead. Keep them exact.
	var mask uint8
	if ql(rx) == 0 && rx != 0 {
		mask |= 1 << 0
	}
	if ql(ry) == 0 && ry != 0 {
		mask |= 1 << 1
	}
	cs := []cand{
		{op: 'a', prec: lp, exactMask: mask,
			nargs: 7, args: [7]float64{rx, ry, rot, laf, sf, et.x - st.ecx, et.y - st.ecy},
			endX: st.ecx + ql(et.x-st.ecx), endY: st.ecy + ql(et.y-st.ecy)},
		{op: 'A', prec: lp, exactMask: mask,
			nargs: 7, args: [7]float64{rx, ry, rot, laf, sf, et.x, et.y},
			endX: ql(et.x), endY: ql(et.y)},
	}
	st.choose(cs)
	st.cx, st.cy = x, y
	st.prevCubic, st.prevQuad = false, false
	st.open = true
}

func (st *state) flushPending() {
	if !st.pending {
		return
	}
	st.pending = false
	x, y := st.px, st.py
	lp := st.prec
	if st.prec >= 0 && st.pendingMin > lp {
		lp = min(st.pendingMin, 12)
	}
	st.nn = 0
	ix, qx := st.num(x, lp)
	iy, qy := st.num(y, lp)
	idx, qdx := st.num(x-st.ecx, lp)
	idy, qdy := st.num(y-st.ecy, lp)
	win := st.choose([]cand{
		{op: 'M', prec: lp, nargs: 2, gi: [7]uint8{ix, iy}, args: [7]float64{x, y}, endX: qx, endY: qy},
		{op: 'm', prec: lp, nargs: 2, gi: [7]uint8{idx, idy}, args: [7]float64{x - st.ecx, y - st.ecy},
			endX: st.ecx + qdx, endY: st.ecy + qdy},
	})
	st.esx, st.esy = win.endX, win.endY
}

// lowerBoundLen is a cheap bound that no encoding of args can beat: at least
// the integer digits of every argument, ignoring signs, fractions, and
// separators. For an arc the two flags are single digits after which the
// emitter needs no separator.
func lowerBoundLen(op byte, args []float64) int {
	arc := op|0x20 == 'a'
	n := 0
	for i, v := range args {
		if arc && (i == 3 || i == 4) {
			n++
			continue
		}
		afterFlag := arc && i == 5
		if v < 0 {
			v = -v
			if v >= 1 {
				n++ // rounding keeps a magnitude of one or more nonzero and signed
			}
		} else if i > 0 && v >= 1 && !afterFlag {
			n++ // starts with a digit after a number: a separator is unavoidable
		}
		switch {
		case v < 10:
			n++
		case v < 100:
			n += 2
		case v < 1000:
			n += 3
		case v < 10000:
			n += 4
		case v < 100000:
			n += 5
		default:
			n += 3 // 1e5 and up may print in exponent form
		}
	}
	return n
}

// candLen computes the exact byte length a candidate will occupy in the
// current emitter context, plus the emitter state it leaves behind, without
// formatting anything. ok is false when any argument needs the slow
// formatting path; the caller then really encodes to measure.
func (st *state) candLen(c *cand) (n int, lastKind byte, lastOpen bool, ok bool) {
	kind, open := st.e.prevKind, st.e.prevOpen
	if c.op != st.implicit || c.nargs == 0 {
		n++
		kind, open = 'l', false
	}
	arc := c.op|0x20 == 'a'
	for i := range int(c.nargs) {
		if arc && (i == 3 || i == 4) {
			if kind == 'n' {
				n++ // a digit right after a number would be absorbed by it
			}
			n++
			kind = 'f'
			continue
		}
		if c.exactMask&(1<<i) != 0 {
			return 0, 0, false, false
		}
		var s numShape
		var fast bool
		if gi := c.gi[i]; gi != 0 {
			g := &st.nums[gi-1]
			if g.state == gRounded {
				g.complete(c.prec)
			}
			s, fast = g.shape, g.state == gFast
		} else {
			s, fast = numInfo(c.args[i], c.prec)
		}
		if !fast {
			return 0, 0, false, false
		}
		if kind == 'n' && !s.headMinus && !(s.headDot && open) {
			n++
		}
		n += s.length
		kind, open = 'n', s.hasDot
	}
	return n, kind, open, true
}

// choose measures every candidate in the current emitter context — by exact
// arithmetic when possible, by really encoding otherwise — then appends only
// the shortest (first wins ties) and advances the emitted state.
func (st *state) choose(cs []cand) *cand {
	if st.absOnly {
		st.absOnly = false
		exact := cs[:0:0]
		for i := range cs {
			if x, y := st.end32(&cs[i]); x == st.sx32 && y == st.sy32 {
				exact = append(exact, cs[i])
			}
		}
		if len(exact) > 0 {
			cs = exact
		}
	}
	best, bestLen := -1, int(^uint(0)>>1)
	var bestKind byte
	var bestOpen bool
	bestEncoded := -1 // scratch index when the best had to be really encoded
	for i := range cs {
		lb := lowerBoundLen(cs[i].op, cs[i].args[:cs[i].nargs])
		if cs[i].op != st.implicit || cs[i].nargs == 0 {
			lb++ // the command letter is emitted
		}
		if lb >= bestLen {
			continue
		}
		if n, kind, open, ok := st.candLen(&cs[i]); ok {
			if n < bestLen {
				best, bestLen = i, n
				bestKind, bestOpen = kind, open
				bestEncoded = -1
			}
			continue
		}
		e := emitter{b: st.scratch[i][:0], numBuf: st.e.numBuf, prevKind: st.e.prevKind, prevOpen: st.e.prevOpen}
		encodeCand(&e, st.implicit, &cs[i], cs[i].prec, &st.nums)
		st.scratch[i] = e.b
		st.e.numBuf = e.numBuf
		if len(e.b) < bestLen {
			best, bestLen = i, len(e.b)
			bestKind, bestOpen = e.prevKind, e.prevOpen
			bestEncoded = i
		}
	}
	if bestEncoded >= 0 {
		st.e.b = append(st.e.b, st.scratch[bestEncoded]...)
		st.e.prevKind, st.e.prevOpen = bestKind, bestOpen
	} else {
		// candLen and the encoder agree by construction; either way the
		// emitter state left by encodeCand is the authority.
		encodeCand(&st.e, st.implicit, &cs[best], cs[best].prec, &st.nums)
	}
	w := &cs[best]
	st.x32, st.y32 = st.end32(w)
	if w.op|0x20 == 'm' {
		st.sx32, st.sy32 = st.x32, st.y32
	}
	st.implicit = nextImplicit(w.op)
	st.ecx, st.ecy = w.endX, w.endY
	if st.collect {
		st.emitted = append(st.emitted, st.denoted(w))
	}
	return w
}

// end32 is where a float32 consumer (Chrome) puts the end of c: absolute
// values parse to the nearest float32, relative ones add to its float32
// current point.
func (st *state) end32(c *cand) (float32, float32) {
	n := int(c.nargs)
	val := func(i int) float32 {
		if gi := c.gi[i]; gi != 0 {
			return float32(st.nums[gi-1].q)
		}
		if c.exactMask&(1<<i) != 0 {
			return float32(c.args[i])
		}
		return float32(quantize(c.args[i], c.prec))
	}
	rel := c.op >= 'a'
	switch c.op | 0x20 {
	case 'z':
		return st.sx32, st.sy32
	case 'h':
		if rel {
			return st.x32 + val(0), st.y32
		}
		return val(0), st.y32
	case 'v':
		if rel {
			return st.x32, st.y32 + val(0)
		}
		return st.x32, val(0)
	}
	if rel {
		return st.x32 + val(n-2), st.y32 + val(n-1)
	}
	return val(n - 2), val(n - 1)
}

// denoted is the command a consumer parses back from this encoding: the
// values the emitted text stands for.
func (st *state) denoted(c *cand) Cmd {
	out := Cmd{Op: c.op}
	if c.nargs == 0 {
		return out
	}
	out.Args = st.arenaArgs(int(c.nargs))
	arc := c.op|0x20 == 'a'
	for i := range int(c.nargs) {
		v := c.args[i]
		if c.exactMask&(1<<i) == 0 && !(arc && (i == 3 || i == 4)) {
			if gi := c.gi[i]; gi != 0 {
				v = st.nums[gi-1].q
			} else {
				v = quantize(v, c.prec)
			}
		}
		out.Args[i] = v
	}
	return out
}

func encodeCand(e *emitter, implicit byte, c *cand, prec int, nums *[16]gnum) {
	if c.op != implicit || c.nargs == 0 {
		e.letter(c.op)
	}
	arc := c.op|0x20 == 'a'
	for i, v := range c.args[:c.nargs] {
		switch {
		case arc && (i == 3 || i == 4):
			e.flag(v)
		case c.exactMask&(1<<i) != 0:
			e.number(v, -1)
		case c.gi[i] != 0:
			g := &nums[c.gi[i]-1]
			if g.state == gRounded {
				g.complete(prec)
			}
			if g.state == gFast {
				e.grid(g, prec) // already rounded: write the grid integer
				continue
			}
			e.number(g.q, prec) // the rounding chosen, which may be coarser than v's
		default:
			e.number(v, prec)
		}
	}
}
