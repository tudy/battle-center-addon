package search

import (
	"maps"
	"slices"
	"sync"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// Source is one searchable group: the tables it reads and the loader that turns their live rows into Docs.
type Source struct {
	Group  string
	Tables []string
	Load   func(s *store.Store, fd *feed.Feed) ([]Doc, error)
	Store  *store.Store // where its tables are when that isn't the index's own store (things: always the live one)
}

// Index holds every source's items in memory. It is brought up to date from the change log before each answer.
type Index struct {
	mu     sync.Mutex
	fd     *feed.Feed
	srcs   []Source
	loaded [][]entry
	seqs   map[*store.Store]int64 // the newest change seq already read of each store; 0 until the first refresh loads everything
	all    []entry
}

// New makes an index over srcs. Nothing is read until the first answer.
func New(s *store.Store, fd *feed.Feed, srcs ...Source) *Index {
	ix := &Index{fd: fd, srcs: slices.Clone(srcs), loaded: make([][]entry, len(srcs)), seqs: map[*store.Store]int64{s: 0}}
	for i := range ix.srcs {
		if ix.srcs[i].Store == nil {
			ix.srcs[i].Store = s
		}
		ix.seqs[ix.srcs[i].Store] = 0
	}
	return ix
}

// Query answers q for v, after bringing the index up to date.
func (ix *Index) Query(q string, v Viewer) ([]Group, error) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if err := ix.refresh(); err != nil {
		return nil, err
	}
	return rank(ix.all, q, v), nil
}

// refresh reloads every source whose table changed since seq. The first call sees every change, so it loads everything.
func (ix *Index) refresh() error {
	touched, seqs := map[*store.Store]map[string]bool{}, map[*store.Store]int64{}
	for s, seq := range ix.seqs {
		cs, max, err := s.Since(seq)
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			continue
		}
		touched[s], seqs[s] = map[string]bool{}, max
		for _, c := range cs {
			touched[s][c.Table] = true
		}
	}
	if len(touched) == 0 {
		return nil
	}
	for i, src := range ix.srcs {
		if !anyTouched(src.Tables, touched[src.Store]) {
			continue
		}
		docs, err := src.Load(src.Store, ix.fd)
		if err != nil {
			return err
		}
		ix.loaded[i] = prepareAll(docs)
	}
	maps.Copy(ix.seqs, seqs)
	ix.all = ix.all[:0]
	for _, es := range ix.loaded {
		ix.all = append(ix.all, es...)
	}
	return nil
}

func anyTouched(tables []string, touched map[string]bool) bool {
	for _, t := range tables {
		if touched[t] {
			return true
		}
	}
	return false
}
