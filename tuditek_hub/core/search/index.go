package search

import (
	"sync"

	"github.com/tudy/tuditek-hub/core/feed"
	"github.com/tudy/tuditek-hub/core/store"
)

// Source is one searchable group: the tables it reads and the loader that turns their live rows into Docs.
type Source struct {
	Group  string
	Tables []string
	Load   func(s *store.Store, fd *feed.Feed) ([]Doc, error)
}

// Index holds every source's items in memory. It is brought up to date from the change log before each answer.
type Index struct {
	mu     sync.Mutex
	s      *store.Store
	fd     *feed.Feed
	srcs   []Source
	loaded [][]entry
	seq    int64 // the newest change seq already read; 0 until the first refresh loads everything
	all    []entry
}

// New makes an index over srcs. Nothing is read until the first answer.
func New(s *store.Store, fd *feed.Feed, srcs ...Source) *Index {
	return &Index{s: s, fd: fd, srcs: srcs, loaded: make([][]entry, len(srcs))}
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
	cs, max, err := ix.s.Since(ix.seq)
	if err != nil {
		return err
	}
	if len(cs) == 0 {
		return nil
	}
	touched := map[string]bool{}
	for _, c := range cs {
		touched[c.Table] = true
	}
	for i, src := range ix.srcs {
		if !anyTouched(src.Tables, touched) {
			continue
		}
		docs, err := src.Load(ix.s, ix.fd)
		if err != nil {
			return err
		}
		ix.loaded[i] = prepareAll(docs)
	}
	ix.seq = max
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
