package httpapi

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"sync"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// Work that prepare-turn used to do one candidate at a time, done ahead on
// several CPUs. Each function fills a cache with exactly the values the serial
// code would compute; the serial code then finds them there, so the order in
// which candidates are built, and every result, stays the same.

// primeFactSeeds scores the seeds' texts and returns each seed's template key.
func (p *prepareTurnRequestPreparation) primeFactSeeds(seeds []prepareTurnPriorityFactSeed, queries []string, query string) []prepareTurnSourceTemplateKey {
	if p == nil {
		return nil
	}
	texts := make([]string, 0, len(seeds))
	for i := range seeds {
		if strings.TrimSpace(seeds[i].Fact.Text) != "" {
			texts = append(texts, seeds[i].Fact.Text)
		}
	}
	p.primeRelevanceScores(queries, query, texts)
	p.primeReadingFingerprints(seeds)
	keys := make([]prepareTurnSourceTemplateKey, len(seeds))
	prepareTurnParallelFor(len(seeds), func(i int) {
		// The fingerprint is already stored on the reading; this only reads it.
		keys[i] = prepareTurnSourceSeedKeyWith(seeds[i], query, seeds[i].Fact.Reading.sourceFingerprint())
	})
	return keys
}

// primeReadingFingerprints fingerprints the seeds' distinct readings.
// Thousands of readings hold the same parts (not copies of them), so each
// worker remembers the digest of every part it has seen.
func (p *prepareTurnRequestPreparation) primeReadingFingerprints(seeds []prepareTurnPriorityFactSeed) {
	queued := map[*prepareTurnMemoryContext]bool{}
	readings := []*prepareTurnMemoryContext{}
	for i := range seeds {
		reading := seeds[i].Fact.Reading
		if reading != nil && reading.fingerprint == ([32]byte{}) && !queued[reading] {
			queued[reading] = true
			readings = append(readings, reading)
		}
	}
	memos := sync.Pool{New: func() any { return map[*prepareTurnMemoryPart][32]byte{} }}
	prepareTurnParallelFor(len(readings), func(i int) {
		digests := memos.Get().(map[*prepareTurnMemoryPart][32]byte)
		defer memos.Put(digests)
		readings[i].fingerprintWith(func(part *prepareTurnMemoryPart) [32]byte {
			digest, ok := digests[part]
			if !ok {
				digest = prepareTurnMemoryPartDigest(*part)
				digests[part] = digest
			}
			return digest
		})
	})
}

// prepareTurnCandidateLineKey names a delivered line before it is rendered:
// "- " + ref + turn + the form's text.
type prepareTurnCandidateLineKey struct {
	ref, turn string
	form      *prepareTurnMemoryForm
}

func (k prepareTurnCandidateLineKey) hash() (sum [sha256.Size]byte) {
	if !k.form.partsText {
		return sha256.Sum256([]byte("- " + k.ref + k.turn + k.form.Text))
	}
	// Tens of thousands of long lines are hashed and most are never delivered,
	// so they are written to a reused buffer instead of rendered as strings.
	text := candidateLineBuffers.Get().(*bytes.Buffer)
	defer candidateLineBuffers.Put(text)
	text.Reset()
	prepareTurnWriteMemoryFormText(text, k.form.Heading, k.form.Parts)
	h := sha256.New()
	h.Write([]byte("- " + k.ref + k.turn))
	h.Write(bytes.TrimSpace(text.Bytes())) // as the form's text is trimmed
	h.Sum(sum[:0])
	return sum
}

var candidateLineBuffers = sync.Pool{New: func() any { return &bytes.Buffer{} }}

// prepareTurnCandidateLineHashes hashes the distinct lines among keys.
func prepareTurnCandidateLineHashes(keys []prepareTurnCandidateLineKey) map[prepareTurnCandidateLineKey][sha256.Size]byte {
	out := make(map[prepareTurnCandidateLineKey][sha256.Size]byte, len(keys))
	distinct := make([]prepareTurnCandidateLineKey, 0, len(keys))
	for _, key := range keys {
		if _, ok := out[key]; !ok {
			out[key] = [sha256.Size]byte{}
			distinct = append(distinct, key)
		}
	}
	sums := make([][sha256.Size]byte, len(distinct))
	prepareTurnParallelFor(len(distinct), func(i int) { sums[i] = distinct[i].hash() })
	for i, key := range distinct {
		out[key] = sums[i]
	}
	return out
}

// prepareTurnPublicMemoryFacts is the part of publicMemorySeeds that depends
// on nothing but the stored memory.
type prepareTurnPublicMemoryFacts struct {
	public     bool // false when nothing of the memory may be shown
	projected  store.Memory
	facts      []prepareTurnPriorityMemoryFact
	projection string
}

func prepareTurnReadPublicMemoryFacts(item store.Memory) prepareTurnPublicMemoryFacts {
	projected, ok := publicMemoryFromCanonical(item)
	if !ok {
		return prepareTurnPublicMemoryFacts{}
	}
	facts, projection := prepareTurnPriorityFactsFromMemory(projected)
	return prepareTurnPublicMemoryFacts{true, projected, facts, projection}
}

// primePublicMemorySeeds reads the memories' facts on several CPUs;
// publicMemorySeeds then takes them in the caller's order.
func (p *prepareTurnRequestPreparation) primePublicMemorySeeds(items []store.Memory) {
	p.memoryFacts = map[prepareTurnMemoryKey]prepareTurnPublicMemoryFacts{}
	pending := []store.Memory{}
	for _, item := range items {
		_, seeded := p.memorySeeds[prepareTurnMemoryKeyOf(item)]
		_, listed := p.memoryFacts[prepareTurnMemoryKeyOf(item)]
		if !seeded && !listed {
			p.memoryFacts[prepareTurnMemoryKeyOf(item)] = prepareTurnPublicMemoryFacts{}
			pending = append(pending, item)
		}
	}
	read := make([]prepareTurnPublicMemoryFacts, len(pending))
	prepareTurnParallelFor(len(pending), func(i int) { read[i] = prepareTurnReadPublicMemoryFacts(pending[i]) })
	for i, item := range pending {
		p.memoryFacts[prepareTurnMemoryKeyOf(item)] = read[i]
	}
}

// memoizedStringCheck asks check once per distinct value. It is not safe for
// concurrent use.
func memoizedStringCheck(check func(string) bool) func(string) bool {
	known := map[string]bool{}
	return func(value string) bool {
		result, ok := known[value]
		if !ok {
			result = check(value)
			known[value] = result
		}
		return result
	}
}
