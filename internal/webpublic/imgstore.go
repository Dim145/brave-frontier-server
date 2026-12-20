package webpublic

// Images the site builds itself (battle animations, downscaled artwork): kept in memory,
// bounded in bytes, the least recently served dropped first. The same image is built only
// once at a time (those who ask for it meanwhile wait for that build), the builds of the
// whole site share a few turns (so that the site never takes the processor from the game),
// and a new build is debited from the budget of the address that asks for it. The images a
// store is told to pin (pin) are kept apart, out of the least-recently-served order, so that
// requests for other images cannot push them out.

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
)

var (
	errBuildBusy = errors.New("too many images being built")
	errBuildRate = errors.New("too many images built for this address")
)

// imageKey names a built image: a unit and a kind (battle sequence, artwork height).
type imageKey struct {
	id   int32
	kind int
}

// builtImage is a built image.
type builtImage struct {
	key  imageKey
	sig  string // identity of the source files: the image is valid only for them
	body []byte
	etag string
}

func newBuiltImage(key imageKey, sig string, body []byte) *builtImage {
	sum := sha256.Sum256(body)
	return &builtImage{key: key, sig: sig, body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
}

// buildJob is a build in progress; those who ask for one of its images wait for it.
type buildJob struct {
	done   chan struct{}
	images []*builtImage
	err    error
}

// imageStore holds built images.
type imageStore struct {
	sem    chan struct{} // the build turns, shared by the stores of a site
	budget *limiter      // new builds per address
	// Bounds; the tests tighten them.
	maxBytes, maxEntry int
	wait               time.Duration // a visitor's longest wait for a turn (0: none), passed to get by the owner

	mu    sync.Mutex
	cache map[imageKey]*list.Element // value: *builtImage
	order *list.List                 // from the most recently served to the oldest
	bytes int
	jobs  map[imageKey]*buildJob
	// The pinned images: pins names them, pinned holds those built (pinBytes, at most
	// maxBytes; beyond that they go to the order like the others).
	pins     map[imageKey]bool
	pinned   map[imageKey]*builtImage
	pinBytes int

	built, tries int // builds made, builds started (tests)
}

// buildTurns returns the number of builds the site runs at once: 1, 2 from four processors.
func buildTurns() int {
	if runtime.GOMAXPROCS(0) >= 4 {
		return 2
	}
	return 1
}

func newImageStore(sem chan struct{}, budget *limiter, maxBytes, maxEntry int, wait time.Duration) *imageStore {
	return &imageStore{sem: sem, budget: budget, maxBytes: maxBytes, maxEntry: maxEntry, wait: wait,
		cache: map[imageKey]*list.Element{}, order: list.New(), jobs: map[imageKey]*buildJob{},
		pins: map[imageKey]bool{}, pinned: map[imageKey]*builtImage{}}
}

// lookup returns the image kept under key, if it is still valid for sig. Called with mu held.
func (s *imageStore) lookup(key imageKey, sig string) *builtImage {
	if img := s.pinned[key]; img != nil {
		if img.sig == sig {
			return img
		}
		s.unpin(img)
		return nil
	}
	el := s.cache[key]
	if el == nil {
		return nil
	}
	img := el.Value.(*builtImage)
	if img.sig != sig {
		s.drop(el)
		return nil
	}
	s.order.MoveToFront(el)
	return img
}

func (s *imageStore) drop(el *list.Element) {
	img := s.order.Remove(el).(*builtImage)
	delete(s.cache, img.key)
	s.bytes -= len(img.body)
}

func (s *imageStore) unpin(img *builtImage) {
	delete(s.pinned, img.key)
	s.pinBytes -= len(img.body)
}

// keep keeps the image: apart if it is pinned (and room is left), otherwise in the order,
// the least recently served ones going to stay under maxBytes. An image larger than maxEntry
// is served without being kept. Called with mu held.
func (s *imageStore) keep(img *builtImage) {
	if len(img.body) > s.maxEntry {
		return
	}
	if old := s.pinned[img.key]; old != nil {
		s.unpin(old)
	}
	if el := s.cache[img.key]; el != nil {
		s.drop(el)
	}
	if s.pins[img.key] && s.pinBytes+len(img.body) <= s.maxBytes {
		s.pinned[img.key] = img
		s.pinBytes += len(img.body)
		return
	}
	s.cache[img.key] = s.order.PushFront(img)
	s.bytes += len(img.body)
	for s.bytes > s.maxBytes {
		s.drop(s.order.Back())
	}
}

// kept reports whether the image key is kept and valid for sig.
func (s *imageStore) kept(key imageKey, sig string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lookup(key, sig) != nil
}

// pin makes keys the pinned images: those kept move apart, and those no longer named go back
// to the order.
func (s *imageStore) pin(keys []imageKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pins = make(map[imageKey]bool, len(keys))
	for _, k := range keys {
		s.pins[k] = true
	}
	for k, img := range s.pinned {
		if !s.pins[k] {
			s.unpin(img)
			s.keep(img)
		}
	}
	for _, k := range keys {
		if el := s.cache[k]; el != nil {
			s.keep(el.Value.(*builtImage))
		}
	}
}

// clear drops every kept image, pinned or not (the pins stay); a build in progress finishes
// and keeps its own.
func (s *imageStore) clear() {
	s.mu.Lock()
	for s.order.Len() > 0 {
		s.drop(s.order.Back())
	}
	s.pinned, s.pinBytes = map[imageKey]*builtImage{}, 0
	s.mu.Unlock()
}

// get returns the image key, valid for the source files sig: kept, or built by build, which
// returns every image of the job jobKey (a build may give several, the idle sequence and its
// still image for example). One build per job at a time, in its turn (errBuildBusy after
// waiting wait for one, at once if 0); charge: a new build is debited from the budget of the
// address ip (errBuildRate beyond it; the warm-up builds on behalf of no visitor and is not
// charged). failed is called once, by the request that built, when the build fails other than
// for lack of a turn.
func (s *imageStore) get(ctx context.Context, ip string, key, jobKey imageKey, sig string, charge bool, wait time.Duration, now time.Time,
	build func() ([]*builtImage, error), failed func(error)) (*builtImage, error) {
	s.mu.Lock()
	if img := s.lookup(key, sig); img != nil {
		s.mu.Unlock()
		return img, nil
	}
	job := s.jobs[jobKey]
	lead := job == nil
	if lead {
		if charge && !s.budget.allow(ip, now) {
			s.mu.Unlock()
			return nil, errBuildRate
		}
		job = &buildJob{done: make(chan struct{})}
		s.jobs[jobKey] = job
		s.tries++
	}
	s.mu.Unlock()

	if lead {
		func() {
			// Whatever happens, those waiting are released: a game file that the build would
			// not support must not block anyone.
			defer func() {
				if p := recover(); p != nil {
					job.images, job.err = nil, fmt.Errorf("build interrupted: %v", p)
				}
				s.mu.Lock()
				delete(s.jobs, jobKey)
				for _, img := range job.images {
					s.keep(img)
				}
				if job.err == nil {
					s.built++
				}
				s.mu.Unlock()
				if job.err != nil && !errors.Is(job.err, errBuildBusy) && failed != nil {
					failed(job.err)
				}
				close(job.done)
			}()
			job.images, job.err = s.turn(build, wait)
		}()
	} else {
		select {
		case <-job.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if job.err != nil {
		return nil, job.err
	}
	for _, img := range job.images {
		if img.key == key {
			return img, nil
		}
	}
	return nil, errNoImage
}

// errNoImage: the build did not give the image asked for.
var errNoImage = errors.New("image missing")

// turn runs build in a turn, waiting at most wait for one (none if wait is 0).
func (s *imageStore) turn(build func() ([]*builtImage, error), wait time.Duration) ([]*builtImage, error) {
	select {
	case s.sem <- struct{}{}:
	default:
		if wait <= 0 {
			return nil, errBuildBusy
		}
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case s.sem <- struct{}{}:
		case <-t.C:
			return nil, errBuildBusy
		}
	}
	defer func() { <-s.sem }()
	return build()
}

// stats returns images kept (pinned included), their bytes, builds made.
func (s *imageStore) stats() (images, bytes, built int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cache) + len(s.pinned), s.bytes + s.pinBytes, s.built
}

// pinStats returns the pinned images kept and their bytes.
func (s *imageStore) pinStats() (images, bytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pinned), s.pinBytes
}
