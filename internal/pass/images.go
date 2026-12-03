package pass

import (
	"encoding/base64"
	"strings"
	"sync"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/raster"
)

// OptimizeImages recompresses PNG and JPEG images embedded as base64 data
// URIs, keeping every decoded pixel, and drops the line breaks inside the
// base64 text. The cache spares the later rounds of the pipeline.
func OptimizeImages(doc *dom.Node, cache *PathCache) {
	type target struct {
		n    *dom.Node
		attr string
		val  string
		out  string
	}
	var targets []*target
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		for _, name := range []string{"href", "xlink:href"} {
			v, ok := n.AttrValue(name)
			if ok && imageDataURI(v) {
				targets = append(targets, &target{n: n, attr: name, val: v})
			}
		}
		return true
	})
	if len(targets) == 0 {
		return
	}
	budget := newWeightedSem(imageMemory)
	parallelFor(len(targets), func(i int) {
		t := targets[i]
		cache.mu.Lock()
		out, hit := cache.images[t.val]
		cache.mu.Unlock()
		if !hit {
			out = recompressDataURI(t.val, budget)
			cache.mu.Lock()
			cache.images[t.val] = out
			cache.images[out] = out
			cache.mu.Unlock()
		}
		t.out = out
	})
	for _, t := range targets {
		if len(t.out) < len(t.val) {
			t.n.SetAttr(t.attr, t.out)
		}
	}
}

// imageDataURI reports whether v is a base64 PNG or JPEG data URI.
func imageDataURI(v string) bool {
	head, _, ok := strings.Cut(v, ",")
	if !ok || len(head) > 64 {
		return false
	}
	head = strings.ToLower(strings.TrimSpace(head))
	return strings.HasSuffix(head, ";base64") &&
		(strings.HasPrefix(head, "data:image/png") || strings.HasPrefix(head, "data:image/jpeg") || strings.HasPrefix(head, "data:image/jpg"))
}

// imageMemory bounds the decoded image data held at once across the images
// of a document, so many large images cannot add up to gigabytes.
const imageMemory = 256 << 20

// weightedSem admits work while the sum of the admitted weights stays
// within its capacity; a single weight above it runs alone.
type weightedSem struct {
	mu   sync.Mutex
	cond *sync.Cond
	cap  int
	used int
}

func newWeightedSem(capacity int) *weightedSem {
	s := &weightedSem{cap: capacity}
	s.cond = sync.NewCond(&s.mu)
	return s
}

func (s *weightedSem) acquire(w int) int {
	w = min(w, s.cap)
	s.mu.Lock()
	for s.used+w > s.cap {
		s.cond.Wait()
	}
	s.used += w
	s.mu.Unlock()
	return w
}

func (s *weightedSem) release(w int) {
	s.mu.Lock()
	s.used -= w
	s.mu.Unlock()
	s.cond.Broadcast()
}

// recompressDataURI returns the shortest equivalent of a base64 image data
// URI, or v itself when its payload does not decode.
func recompressDataURI(v string, budget *weightedSem) string {
	head, payload, _ := strings.Cut(v, ",")
	payload = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', '\f':
			return -1
		}
		return r
	}, payload)
	img, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return v
	}
	w := budget.acquire(raster.WorkingSet(img))
	defer budget.release(w)
	// The payload's own signature decides: a data URI's media type can be
	// wrong, and each optimizer refuses what is not its format.
	out, ok := raster.OptimizePNG(img)
	if !ok {
		out, ok = raster.OptimizeJPEG(img)
	}
	if !ok {
		out = img
	}
	if s := head + "," + base64.StdEncoding.EncodeToString(out); len(s) < len(v) {
		return s
	}
	return v
}
