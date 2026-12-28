package vector

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// storedListings keeps the documents of exhaustive searches across requests,
// without their embeddings. Reading thousands of documents took seconds of
// every request, and a turn's save changes only a few of them: writes mark the
// ids they change, and the next search reads those again.
type storedListings struct {
	mu     sync.Mutex
	recent []*storedListing // least recently used first
}

// storedListing is every document that matches one filter.
type storedListing struct {
	key string

	mu   sync.Mutex
	docs []VectorDocument
	at   map[string]int // a document's index in docs
	// complete is set once all documents were read; until then, and after a
	// failed read, the next search reads all of them.
	complete bool
	changed  map[string]bool // guarded by storedListings.mu
}

const (
	// Listings of a session's whole history are large, and one user works in
	// one or two sessions at a time, with two listings each.
	storedListingsKept = 4
	// Past this many changes reading everything again is no slower.
	storedListingMaxChanged = 2000
)

func (l *storedListings) get(key string) *storedListing {
	l.mu.Lock()
	defer l.mu.Unlock()
	at := slices.IndexFunc(l.recent, func(listing *storedListing) bool { return listing.key == key })
	if at < 0 {
		listing := &storedListing{key: key, changed: map[string]bool{}}
		l.recent = append(l.recent, listing)
		if len(l.recent) > storedListingsKept {
			l.recent = slices.Clone(l.recent[1:])
		}
		return listing
	}
	listing := l.recent[at]
	l.recent = append(slices.Delete(l.recent, at, at+1), listing)
	return listing
}

func (l *storedListings) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recent = nil
}

// forget marks documents that a write is about to change.
func (l *storedListings) forget(docs []VectorDocument) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.recent[:0:0]
	for _, listing := range l.recent {
		for _, doc := range docs {
			listing.changed[strings.TrimSpace(doc.ID)] = true
		}
		if len(listing.changed) <= storedListingMaxChanged {
			kept = append(kept, listing)
		}
	}
	l.recent = kept
}

func (l *storedListings) takeChanged(listing *storedListing) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(listing.changed))
	for id := range listing.changed {
		ids = append(ids, id)
	}
	clear(listing.changed)
	slices.Sort(ids)
	return ids
}

// listedDocuments returns every document that matches where. The caller holds
// the mutation fence for reading, may change the slice, but not the metadata.
func (s *chromaStore) listedDocuments(ctx context.Context, ref, key string, where map[string]any) ([]VectorDocument, bool) {
	stored := storedEmbeddingsFrom(ctx)
	if stored == nil {
		listing := &storedListing{}
		ok := s.readListing(ctx, ref, where, listing)
		return listing.docs, ok
	}
	listing := stored.listings.get(ref + "\x00" + key)
	listing.mu.Lock()
	defer listing.mu.Unlock()
	changed := stored.listings.takeChanged(listing)
	if listing.complete && len(changed) > 0 {
		listing.complete = s.readChanged(ctx, ref, where, listing, changed)
	}
	if !listing.complete {
		listing.complete = s.readListing(ctx, ref, where, listing)
	}
	return slices.Clone(listing.docs), listing.complete
}

// readListing reads all documents of a listing.
func (s *chromaStore) readListing(ctx context.Context, ref string, where map[string]any, listing *storedListing) bool {
	listing.docs, listing.at = nil, map[string]int{}
	for offset := 0; ; offset += exhaustiveListPageSize {
		read, ok := s.readListed(ctx, ref, where, map[string]any{"limit": exhaustiveListPageSize, "offset": offset})
		if !ok {
			return false
		}
		for _, doc := range read {
			if _, known := listing.at[doc.ID]; !known {
				listing.at[doc.ID] = len(listing.docs)
				listing.docs = append(listing.docs, doc)
			}
		}
		if len(read) < exhaustiveListPageSize {
			return true
		}
	}
}

// readChanged brings a listing up to date with writes of these ids.
func (s *chromaStore) readChanged(ctx context.Context, ref string, where map[string]any, listing *storedListing, ids []string) bool {
	read, ok := s.readListed(ctx, ref, where, map[string]any{"ids": ids})
	if !ok {
		return false
	}
	gone := map[string]bool{}
	for _, id := range ids {
		if _, known := listing.at[id]; known {
			gone[id] = true
		}
	}
	for _, doc := range read {
		if at, known := listing.at[doc.ID]; known {
			listing.docs[at] = doc
			delete(gone, doc.ID)
		} else {
			listing.at[doc.ID] = len(listing.docs)
			listing.docs = append(listing.docs, doc)
		}
	}
	if len(gone) > 0 {
		listing.docs = slices.DeleteFunc(listing.docs, func(doc VectorDocument) bool { return gone[doc.ID] })
		clear(listing.at)
		for i := range listing.docs {
			listing.at[listing.docs[i].ID] = i
		}
	}
	return true
}

func (s *chromaStore) readListed(ctx context.Context, ref string, where, body map[string]any) ([]VectorDocument, bool) {
	body["include"] = []string{"metadatas", "documents"}
	if len(where) > 0 {
		body["where"] = where
	}
	var out struct {
		IDs       []string         `json:"ids"`
		Documents []string         `json:"documents"`
		Metadatas []map[string]any `json:"metadatas"`
	}
	if _, err := s.doJSON(ctx, http.MethodPost, s.collectionOperationPath(ref, "get"), body, &out, http.StatusOK); err != nil {
		return nil, false
	}
	docs := make([]VectorDocument, len(out.IDs))
	for i, id := range out.IDs {
		meta, text := map[string]any{}, ""
		if i < len(out.Metadatas) && out.Metadatas[i] != nil {
			meta = out.Metadatas[i]
		}
		if i < len(out.Documents) {
			text = out.Documents[i]
		}
		docs[i] = vectorDocumentFromChroma(id, text, meta)
	}
	return docs, true
}
