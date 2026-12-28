package httpapi

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"io"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"
)

// prepareTurnTextIDs numbers texts in first-seen order. A text whose storage
// was seen before is found without hashing its contents.
type prepareTurnTextIDs struct {
	ids       map[string]int32
	byStorage map[prepareTurnTextStorage]int32
}

func (t *prepareTurnTextIDs) id(text string) int32 {
	storage := prepareTurnStorageOf(text)
	if id, ok := t.byStorage[storage]; ok {
		return id
	}
	id, ok := t.ids[text]
	if !ok {
		id = int32(len(t.ids))
		t.ids[text] = id
	}
	if t.byStorage == nil {
		t.byStorage = map[prepareTurnTextStorage]int32{}
	}
	t.byStorage[storage] = id
	return id
}

func (p *prepareTurnRequestPreparation) sourceSeedKey(seed prepareTurnPriorityFactSeed, query string) prepareTurnSourceTemplateKey {
	return prepareTurnSourceSeedKeyWith(seed, query, p.readingFingerprint(seed.Fact.Reading))
}

func prepareTurnSourceSeedKeyWith(seed prepareTurnPriorityFactSeed, query string, readingFingerprint [32]byte) prepareTurnSourceTemplateKey {
	if source, ok := prepareTurnSourceSeedDigest(seed); ok {
		return prepareTurnSourceTemplateKey{source, prepareTurnStorageOf(query), readingFingerprint}
	}
	return prepareTurnSourceTemplateKey{prepareTurnSourceSeedJSONDigest(seed), prepareTurnStorageOf(query), readingFingerprint}
}

// prepareTurnSourceSeedDigest hashes the fields prepareTurnSourceSeedJSONDigest
// encodes, without encoding the long texts as JSON: two seeds get the same
// digest exactly when they have the same JSON. It reports false for a seed
// whose JSON is not a plain function of its fields (invalid UTF-8, which JSON
// replaces, or a value JSON cannot encode); those use the JSON digest.
func prepareTurnSourceSeedDigest(seed prepareTurnPriorityFactSeed) ([32]byte, bool) {
	w := prepareTurnSeedDigestWriter{h: sha256.New()}
	fact := &seed.Fact
	w.strings(seed.SourceRef, seed.RenderedSourceTable, seed.Lane, seed.SourceTable, seed.Tier)
	w.strings(fact.SourceSession)
	w.stringList(fact.ExplicitRefs)
	w.json(fact.KnowledgeBoundaries)
	w.strings(fact.SourcePath, fact.SourceFieldPath, fact.StateSlot)
	w.json(fact.TemporalContext)
	w.strings(fact.Text, fact.FamilyKey, fact.ValueKey, fact.LifecycleKey, fact.LifecycleTransition,
		fact.EntitySurface, fact.SpeakerSurface, fact.LocationSurface, fact.StorylineSurface,
		fact.MemoryRole, fact.MetadataKey)
	w.bools(fact.Structured, fact.ArrayOrdinalPath)
	w.strings(fact.Visibility, fact.PerspectiveOwner)
	w.stringList(fact.AllowedViewers)
	w.json(seed.SourceRowID)
	w.strings(seed.SourceOccurrence)
	w.ints(seed.SourceTurn, seed.FieldObservationTurn)
	w.float(seed.Importance)
	w.bools(seed.ImportancePresent)
	w.strings(seed.Visibility, seed.PerspectiveOwner)
	w.stringList(seed.AllowedViewers)
	w.strings(seed.ProjectionSource, seed.ParentLineKey)
	w.ints(seed.SourceFactCount)
	if w.unusable {
		return [32]byte{}, false
	}
	var sum [32]byte
	w.h.Sum(sum[:0])
	return sum, true
}

type prepareTurnSeedDigestWriter struct {
	h        hash.Hash
	scratch  [8]byte
	unusable bool
}

func (w *prepareTurnSeedDigestWriter) length(n int) {
	binary.LittleEndian.PutUint64(w.scratch[:], uint64(n))
	w.h.Write(w.scratch[:])
}

func (w *prepareTurnSeedDigestWriter) strings(values ...string) {
	for _, value := range values {
		if !utf8.ValidString(value) {
			w.unusable = true
		}
		w.length(len(value))
		io.WriteString(w.h, value)
	}
}

// stringList keeps a nil list (JSON null) apart from an empty one.
func (w *prepareTurnSeedDigestWriter) stringList(values []string) {
	if values == nil {
		w.length(-1)
		return
	}
	w.length(len(values))
	w.strings(values...)
}

func (w *prepareTurnSeedDigestWriter) ints(values ...int) {
	for _, value := range values {
		w.length(value)
	}
}

func (w *prepareTurnSeedDigestWriter) bools(values ...bool) {
	for _, value := range values {
		if value {
			w.length(1)
		} else {
			w.length(0)
		}
	}
}

// float: JSON writes each finite float64 as its own shortest form, so equal
// bits and equal JSON coincide; JSON cannot encode the others.
func (w *prepareTurnSeedDigestWriter) float(value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		w.unusable = true
	}
	binary.LittleEndian.PutUint64(w.scratch[:], math.Float64bits(value))
	w.h.Write(w.scratch[:])
}

// Same value as sourceFingerprint; digests of parts shared by many readings are
// computed once per request. Without a preparation it hashes directly.
func (p *prepareTurnRequestPreparation) readingFingerprint(c *prepareTurnMemoryContext) [32]byte {
	if p == nil {
		return c.sourceFingerprint()
	}
	return c.fingerprintWith(func(part *prepareTurnMemoryPart) [32]byte { return p.partDigest(*part) })
}

// partDigest is prepareTurnMemoryPartDigest(part). A part is usually a copy
// of one seen before, sharing its strings; it is found by their storage and
// confirmed by comparing contents, without hashing or joining long texts.
func (p *prepareTurnRequestPreparation) partDigest(part prepareTurnMemoryPart) [32]byte {
	storage := prepareTurnPartStorageHash(part)
	for _, stored := range p.partDigestsByStorage[storage] {
		if prepareTurnSameMemoryPart(stored.part, part) {
			return stored.digest
		}
	}
	digest := p.partDigestByContent(part)
	// The stored copy owns its fact list: copies of a part share a backing
	// array that a later append may overwrite.
	stored := part
	if part.FactTexts != nil {
		stored.FactTexts = append(make([]string, 0, len(part.FactTexts)), part.FactTexts...)
	}
	p.partDigestsByStorage[storage] = append(p.partDigestsByStorage[storage], prepareTurnStoredPartDigest{stored, digest})
	return digest
}

type prepareTurnStoredPartDigest struct {
	part   prepareTurnMemoryPart
	digest [32]byte
}

// prepareTurnPartStorageHash mixes where a part's strings are stored, not
// what they hold; equal parts in different storage only miss the shortcut.
func prepareTurnPartStorageHash(part prepareTurnMemoryPart) uint64 {
	h := uint64(14695981039346656037)
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
		h ^= h >> 29
	}
	str := func(s string) {
		mix(uint64(uintptr(unsafe.Pointer(unsafe.StringData(s)))))
		mix(uint64(len(s)))
	}
	str(part.Key)
	str(part.Label)
	str(part.Value)
	str(part.DeliveryLabel)
	flags := uint64(0)
	if part.ReferenceOnly {
		flags |= 1
	}
	if part.FactTexts == nil {
		flags |= 2
	}
	mix(flags)
	mix(uint64(len(part.FactTexts)))
	for _, text := range part.FactTexts {
		str(text)
	}
	return h
}

func prepareTurnSameMemoryPart(a, b prepareTurnMemoryPart) bool {
	if a.Key != b.Key || a.Label != b.Label || a.Value != b.Value || a.DeliveryLabel != b.DeliveryLabel ||
		a.ReferenceOnly != b.ReferenceOnly || (a.FactTexts == nil) != (b.FactTexts == nil) || len(a.FactTexts) != len(b.FactTexts) {
		return false
	}
	for i := range a.FactTexts {
		if a.FactTexts[i] != b.FactTexts[i] {
			return false
		}
	}
	return true
}

func (p *prepareTurnRequestPreparation) partDigestByContent(part prepareTurnMemoryPart) [32]byte {
	key := prepareTurnPartDigestKey{part.Key, part.Label, part.Value, part.DeliveryLabel, part.ReferenceOnly, part.FactTexts == nil, ""}
	if len(part.FactTexts) > 0 {
		var facts strings.Builder
		for _, text := range part.FactTexts {
			facts.WriteString(strconv.Itoa(len(text)))
			facts.WriteByte(':')
			facts.WriteString(text)
		}
		key.facts = facts.String()
	}
	digest, ok := p.partDigests[key]
	if !ok {
		digest = prepareTurnMemoryPartDigest(part)
		p.partDigests[key] = digest
	}
	return digest
}

// Distinct parts give distinct keys: facts are length-prefixed and nil and
// empty fact lists are kept apart.
type prepareTurnPartDigestKey struct {
	key, label, value, deliveryLabel string
	referenceOnly, factsNil          bool
	facts                            string
}

// nil when the request has no preparation; callers then analyze text directly.
func prepareTurnPreparationLexicalText(p *prepareTurnRequestPreparation) func(string) prepareTurnPriorityLexicalText {
	if p == nil {
		return nil
	}
	return p.lexicalText
}

// A memoized lexical scorer for one query list. Scores are pure, so values
// may be filled ahead of the calls that read them.
type prepareTurnRelevanceMemo struct {
	queries  []string
	fallback string
	score    func(string) float64
	texts    *prepareTurnTextIDs
	// Scores by text id; known marks the ids that have one.
	values []float64
	known  []bool
}

func (m *prepareTurnRelevanceMemo) get(text string) float64 {
	return m.getID(m.texts.id(text), text)
}

func (m *prepareTurnRelevanceMemo) getID(id int32, text string) float64 {
	if m.has(id) {
		return m.values[id]
	}
	value := m.score(text)
	m.set(id, value)
	return value
}

func (m *prepareTurnRelevanceMemo) has(id int32) bool {
	return int(id) < len(m.known) && m.known[id]
}

func (m *prepareTurnRelevanceMemo) set(id int32, value float64) {
	if grow := int(id) + 1 - len(m.known); grow > 0 {
		m.known = append(m.known, make([]bool, grow)...)
		m.values = append(m.values, make([]float64, grow)...)
	}
	m.known[id], m.values[id] = true, value
}

const prepareTurnPrimeMinTexts = 16

// primeRelevanceScores fills the memos read by relevanceScorer(queries,
// fallback) for texts, computing missing scores concurrently. Each worker
// scores with its own scorer; analyses are cached as lexicalText would.
func (p *prepareTurnRequestPreparation) primeRelevanceScores(queries []string, fallback string, texts []string) {
	// A few texts are scored sooner by the scorer that is already prepared.
	if p == nil || len(texts) < prepareTurnPrimeMinTexts {
		return
	}
	memos := p.relevanceMemos(queries, fallback)
	p.primeLexicalTexts(texts)
	ids := make([]int32, len(texts))
	for i, text := range texts {
		ids[i] = p.scoredTexts.id(text)
	}
	queued := make([]bool, len(p.scoredTexts.ids))
	for _, memo := range memos {
		missing, missingIDs := []string{}, []int32{}
		for i, text := range texts {
			if id := ids[i]; !memo.has(id) && !queued[id] {
				queued[id] = true
				missing, missingIDs = append(missing, text), append(missingIDs, id)
			}
		}
		scores := prepareTurnParallelScores(missing, func() func(string) float64 {
			return prepareTurnPriorityRelevanceScorer(memo.queries, memo.fallback, p.cachedLexicalText)
		})
		for i, id := range missingIDs {
			memo.set(id, scores[i])
			queued[id] = false
		}
	}
}

// primeLexicalTexts analyzes uncached texts concurrently and caches them in
// first-seen order, with one tokenize call each as lexicalText records.
func (p *prepareTurnRequestPreparation) primeLexicalTexts(texts []string) {
	missing := []string{}
	queued := map[string]bool{}
	for _, text := range texts {
		if _, ok := p.lexicalTexts[text]; !ok && !queued[text] {
			queued[text] = true
			missing = append(missing, text)
		}
	}
	if len(missing) == 0 {
		return
	}
	started := time.Now()
	analyzed := make([]prepareTurnPriorityLexicalText, len(missing))
	prepareTurnParallelFor(len(missing), func(i int) {
		analyzed[i] = prepareTurnPriorityAnalyzeText(missing[i])
	})
	for i, text := range missing {
		p.lexicalTexts[text] = analyzed[i]
	}
	p.measurement().record("assembly.tokenize", len(missing), time.Since(started))
}

// primeRecallEvidence matches every prepared memory against the query
// concurrently. Matchers keep per-query caches, so each worker has its own.
func (p *prepareTurnRequestPreparation) primeRecallEvidence(query string) map[prepareTurnMemoryKey]prepareTurnRecallEvidence {
	items := make([]prepareTurnMemoryKey, 0, len(p.recall))
	prepared := make([]prepareTurnRecallMemory, 0, len(p.recall))
	for item, value := range p.recall {
		items, prepared = append(items, item), append(prepared, value)
	}
	evidence := make([]prepareTurnRecallEvidence, len(items))
	workers := min(runtime.GOMAXPROCS(0), len(items))
	prepareTurnParallelFor(workers, func(worker int) {
		match := prepareTurnMemoryRecallMatcher(query)
		for i := worker; i < len(items); i += workers {
			evidence[i] = match(prepared[i])
		}
	})
	values := make(map[prepareTurnMemoryKey]prepareTurnRecallEvidence, len(items))
	for i, item := range items {
		values[item] = evidence[i]
	}
	return values
}
