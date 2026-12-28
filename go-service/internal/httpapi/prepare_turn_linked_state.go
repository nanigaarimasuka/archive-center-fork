package httpapi

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"sync"
	"unsafe"
)

// A fact that names a character is read together with that character's current
// states. In a long session ten thousand facts name the same few characters,
// and each reading then ends with the same hundreds of parts. Such a run of
// parts is built once and shared: whatever later steps derive from the parts
// (digest, display text, length, words) is derived once per run instead of
// once per reading.

// prepareTurnLinkedState is one current state as it is attached to facts.
type prepareTurnLinkedState struct {
	parts []*prepareTurnMemoryPart
	// digests are the parts' digests, one after the other.
	digests []byte
	form    []*prepareTurnMemoryFormPart
	// delivered is form as the final prompt shows it.
	delivered []*prepareTurnMemoryFormPart
	runes     prepareTurnTextRunes
}

func newPrepareTurnLinkedState(parts []*prepareTurnMemoryPart) *prepareTurnLinkedState {
	state := &prepareTurnLinkedState{parts: parts}
	cost := prepareTurnRowCost{valid: true}
	for _, part := range parts {
		digest := prepareTurnMemoryPartDigest(*part)
		state.digests = append(state.digests, digest[:]...)
		formPart := &prepareTurnMemoryFormPart{Key: part.Key, Text: prepareTurnReadingPartText(part), DeliveryText: prepareTurnReadingPartDelivery(part)}
		state.form = append(state.form, formPart)
		cost.addFormPart(measurePrepareTurnText(formPart.Text))
	}
	state.delivered = prepareTurnMemoryDeliveryParts(state.form)
	state.runes = cost.runes()
	return state
}

// prepareTurnLinkedRun is the states attached to a fact, in order.
type prepareTurnLinkedRun struct {
	states []*prepareTurnLinkedState
	parts  []*prepareTurnMemoryPart
	digest [sha256.Size]byte
	// separable: see prepareTurnLinkedRunIsSeparable.
	separable bool

	once sync.Once
	view prepareTurnLinkedRunView
}

// prepareTurnLinkedRunView is a run's share of the forms that hold it.
type prepareTurnLinkedRunView struct {
	form, delivered []*prepareTurnMemoryFormPart
	runes           prepareTurnTextRunes // each part after a newline and its indent
	distinct        bool                 // no two delivered parts have the same key and text
}

func newPrepareTurnLinkedRun(states []*prepareTurnLinkedState) *prepareTurnLinkedRun {
	run := &prepareTurnLinkedRun{states: states}
	size := 0
	for _, state := range states {
		size += len(state.parts)
	}
	run.parts = make([]*prepareTurnMemoryPart, 0, size)
	h := sha256.New()
	for _, state := range states {
		run.parts = append(run.parts, state.parts...)
		h.Write(state.digests)
	}
	h.Sum(run.digest[:0])
	run.separable = prepareTurnLinkedRunIsSeparable(run.parts)
	return run
}

func (r *prepareTurnLinkedRun) forms() *prepareTurnLinkedRunView {
	r.once.Do(func() {
		cost := prepareTurnRowCost{valid: true}
		r.view.form = make([]*prepareTurnMemoryFormPart, 0, len(r.parts))
		r.view.delivered = make([]*prepareTurnMemoryFormPart, 0, len(r.parts))
		for _, state := range r.states {
			r.view.form = append(r.view.form, state.form...)
			r.view.delivered = append(r.view.delivered, state.delivered...)
			cost.add(state.runes)
		}
		r.view.runes = cost.runes()
		r.view.distinct = prepareTurnMemoryPartsDistinct(r.view.delivered)
	})
	return &r.view
}

// prepareTurnLinkedStateKeyPrefix starts the key of every linked state part,
// and of no part a reading has of its own.
const prepareTurnLinkedStateKeyPrefix = "@current/"

// prepareTurnLinkedRunIsSeparable reports whether a reading may treat the run
// as one piece of text: its parts are found by key alone, none is the source
// of another fact, and its first and last values have no outer space that the
// reading's own text would be trimmed of.
func prepareTurnLinkedRunIsSeparable(parts []*prepareTurnMemoryPart) bool {
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if len(part.FactTexts) > 0 || part.Label == "source_session_id" || !strings.HasPrefix(part.Key, prepareTurnLinkedStateKeyPrefix) {
			return false
		}
	}
	for _, edge := range []string{parts[0].Value, parts[len(parts)-1].Value} {
		if edge == "" || strings.TrimSpace(edge) != edge {
			return false
		}
	}
	return true
}

// prepareTurnLinkedRuns shares the runs of one request: facts attached to the
// same states in the same way get the same run.
type prepareTurnLinkedRuns struct {
	variants []*prepareTurnLinkedState
	ids      map[*prepareTurnMemoryPart]int32 // a variant's first part
	runs     map[string]*prepareTurnLinkedRun
}

// variantID is the id of a state's parts as attached in one way; the same
// parts always come as the same slice.
func (l *prepareTurnLinkedRuns) variantID(parts []*prepareTurnMemoryPart) int32 {
	id, ok := l.ids[parts[0]]
	if !ok {
		if l.ids == nil {
			l.ids = map[*prepareTurnMemoryPart]int32{}
		}
		id = int32(len(l.variants))
		l.ids[parts[0]] = id
		l.variants = append(l.variants, newPrepareTurnLinkedState(parts))
	}
	return id
}

func (l *prepareTurnLinkedRuns) run(variants []int32) *prepareTurnLinkedRun {
	key := unsafe.String((*byte)(unsafe.Pointer(unsafe.SliceData(variants))), len(variants)*int(unsafe.Sizeof(variants[0])))
	if run, ok := l.runs[key]; ok {
		return run
	}
	if l.runs == nil {
		l.runs = map[string]*prepareTurnLinkedRun{}
	}
	states := make([]*prepareTurnLinkedState, len(variants))
	for i, id := range variants {
		states[i] = l.variants[id]
	}
	run := newPrepareTurnLinkedRun(states)
	l.runs[strings.Clone(key)] = run
	return run
}

// linkedRun is the shared run among the reading's parts and where it starts,
// or nil. A copy of a reading whose parts were replaced has none.
func (c *prepareTurnMemoryContext) linkedRun() (*prepareTurnLinkedRun, int) {
	run, start := c.linked, c.linkedAt
	if run == nil {
		return nil, 0
	}
	end := start + len(run.parts)
	if end > len(c.Parts) || c.Parts[start] != run.parts[0] || c.Parts[end-1] != run.parts[len(run.parts)-1] {
		return nil, 0
	}
	return run, start
}

// linkedRun is the same for a form and the run's form parts.
func (f *prepareTurnMemoryForm) linkedRun() (*prepareTurnLinkedRun, int) {
	run, start := f.linked, f.linkedAt
	if run == nil {
		return nil, 0
	}
	parts := run.forms().form
	end := start + len(parts)
	if end > len(f.Parts) || f.Parts[start] != parts[0] || f.Parts[end-1] != parts[len(parts)-1] {
		return nil, 0
	}
	return run, start
}

// delivery is the form's delivery parts and whether they are distinct.
// delivered gives each part one delivered copy for all forms.
func (f *prepareTurnMemoryForm) delivery(delivered map[*prepareTurnMemoryFormPart]*prepareTurnMemoryFormPart) (parts []*prepareTurnMemoryFormPart, distinct func() bool) {
	run, start := f.linkedRun()
	if run == nil {
		parts = prepareTurnMemoryDeliveryPartsWith(f.Parts, delivered)
		return parts, func() bool { return prepareTurnMemoryPartsDistinct(parts) }
	}
	view := run.forms()
	before := prepareTurnMemoryDeliveryPartsWith(f.Parts[:start], delivered)
	after := prepareTurnMemoryDeliveryPartsWith(f.Parts[start+len(view.form):], delivered)
	parts = make([]*prepareTurnMemoryFormPart, 0, len(before)+len(view.delivered)+len(after))
	parts = append(append(append(parts, before...), view.delivered...), after...)
	own := append(append(make([]*prepareTurnMemoryFormPart, 0, len(before)+len(after)), before...), after...)
	return parts, func() bool {
		for _, part := range own {
			if strings.HasPrefix(part.Key, prepareTurnLinkedStateKeyPrefix) {
				return prepareTurnMemoryPartsDistinct(parts) // may repeat a part of the run
			}
		}
		return view.distinct && prepareTurnMemoryPartsDistinct(own)
	}
}

// deliveredCharsAtMost bounds the characters of the form's delivery parts, each
// on a line of its own, without building them.
func (f *prepareTurnMemoryForm) deliveredCharsAtMost() int {
	most := f.Chars + len("\n  ")*len(f.Parts)
	for _, part := range f.Parts {
		if part.DeliveryText != nil {
			most += len(*part.DeliveryText)
		}
	}
	return most
}

// prepareTurnReadingValues are the values a reading's meaning joins by "\n":
// its own, with those of a shared run before own[at].
type prepareTurnReadingValues struct {
	own    []string
	linked *prepareTurnLinkedRun
	at     int
}

func (v prepareTurnReadingValues) text() string {
	if v.linked == nil {
		return strings.Join(v.own, "\n")
	}
	values := make([]string, 0, len(v.own)+len(v.linked.parts))
	values = append(values, v.own[:v.at]...)
	for _, part := range v.linked.parts {
		values = append(values, part.Value)
	}
	return strings.Join(append(values, v.own[v.at:]...), "\n")
}

// attachReadingParts gives the fact its own copy of its reading, or a first
// one of its text alone, with parts added.
func (fact *prepareTurnPriorityMemoryFact) attachReadingParts(parts ...*prepareTurnMemoryPart) *prepareTurnMemoryContext {
	var reading prepareTurnMemoryContext
	var before []*prepareTurnMemoryPart
	if fact.Reading != nil {
		reading = *fact.Reading
		before = fact.Reading.Parts
	} else {
		reading.Path = fact.SourcePath
		before = []*prepareTurnMemoryPart{{Key: fact.SourcePath, Value: fact.Text, FactTexts: []string{fact.Text}}}
	}
	reading.Parts = make([]*prepareTurnMemoryPart, 0, len(before)+len(parts))
	reading.Parts = append(append(reading.Parts, before...), parts...)
	reading.fingerprint = [32]byte{}
	fact.Reading = &reading
	return &reading
}

// fingerprint stands for the run among a reading's part digests. No part
// digest is as long, so the two cannot be confused.
func (r *prepareTurnLinkedRun) fingerprint() []byte {
	out := binary.LittleEndian.AppendUint64([]byte("linked run"), uint64(len(r.parts)))
	return append(out, r.digest[:]...)
}
