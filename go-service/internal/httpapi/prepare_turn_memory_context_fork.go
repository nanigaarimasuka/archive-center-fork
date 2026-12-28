package httpapi

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// The fingerprint is only compared for equality. Two readings get the same
// value exactly when their JSON encodings are equal: every exported field is
// hashed length-prefixed (each part through its own digest), invalid UTF-8
// bytes are replaced one by one as JSON does, and nil and empty slices stay
// distinct (null versus []). This avoids marshalling readings that carry
// thousands of linked parts, and lets a request reuse the digest of a part
// shared by many readings; a run of linked parts is hashed as one. A new exported field on either struct must be
// added here.
func (c *prepareTurnMemoryContext) encodedFingerprint(partDigest func(*prepareTurnMemoryPart) [32]byte) [32]byte {
	h := sha256.New()
	prepareTurnFingerprintString(h, c.Path)
	prepareTurnFingerprintString(h, c.Label)
	prepareTurnFingerprintString(h, c.DisplayPath)
	prepareTurnFingerprintSliceHeader(h, c.Parts == nil, len(c.Parts))
	run, runAt := c.linkedRun()
	for i := 0; i < len(c.Parts); i++ {
		if run != nil && i == runAt {
			h.Write(run.fingerprint())
			i += len(run.parts) - 1
			continue
		}
		digest := partDigest(c.Parts[i])
		h.Write(digest[:])
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func prepareTurnMemoryPartDigest(part prepareTurnMemoryPart) [32]byte {
	h := sha256.New()
	prepareTurnFingerprintString(h, part.Key)
	prepareTurnFingerprintString(h, part.Label)
	prepareTurnFingerprintString(h, part.Value)
	prepareTurnFingerprintString(h, part.DeliveryLabel)
	if part.ReferenceOnly {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	prepareTurnFingerprintSliceHeader(h, part.FactTexts == nil, len(part.FactTexts))
	for _, text := range part.FactTexts {
		prepareTurnFingerprintString(h, text)
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func prepareTurnFingerprintLen(h hash.Hash, n int) {
	var scratch [binary.MaxVarintLen64]byte
	h.Write(scratch[:binary.PutUvarint(scratch[:], uint64(n))])
}

func prepareTurnFingerprintString(h hash.Hash, s string) {
	if utf8.ValidString(s) {
		prepareTurnFingerprintLen(h, len(s))
		h.Write([]byte(s))
		return
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	prepareTurnFingerprintLen(h, b.Len())
	h.Write([]byte(b.String()))
}

func prepareTurnFingerprintSliceHeader(h hash.Hash, isNil bool, n int) {
	if isNil {
		h.Write([]byte{0})
		return
	}
	h.Write([]byte{1})
	prepareTurnFingerprintLen(h, n)
}

// prepareTurnMemoryFormChars is utf8.RuneCountInString(form.text()), computed
// from the counts of its pieces: a trimmed, non-empty heading leaves only
// trailing spaces to trim. Invalid UTF-8, where joined bytes could decode
// differently, or an empty heading counts the text itself.
func prepareTurnMemoryFormChars(form *prepareTurnMemoryForm) int {
	cost := prepareTurnRowCost{valid: true}
	heading := measurePrepareTurnText(form.Heading)
	if !cost.add(heading) || heading.runes == 0 {
		return utf8.RuneCountInString(form.text())
	}
	run, runAt := form.linkedRun()
	for i := 0; i < len(form.Parts) && cost.valid; i++ {
		if run != nil && i == runAt {
			cost.add(run.forms().runes)
			i += len(run.forms().form) - 1
			continue
		}
		cost.addFormPart(measurePrepareTurnText(form.Parts[i].Text))
	}
	if !cost.valid {
		return utf8.RuneCountInString(form.text())
	}
	return cost.total - cost.trailing
}

// prepareTurnRenderMemoryFormText is a form's text: strings.TrimSpace of the
// heading, a newline and the "  "-indented part texts joined by newlines.
func prepareTurnRenderMemoryFormText(heading string, parts []*prepareTurnMemoryFormPart) string {
	size := len(heading)
	for _, part := range parts {
		size += len("\n  ") + len(part.Text)
	}
	var text strings.Builder
	text.Grow(size)
	prepareTurnWriteMemoryFormText(&text, heading, parts)
	return strings.TrimSpace(text.String())
}

// prepareTurnWriteMemoryFormText writes that text before trimming.
func prepareTurnWriteMemoryFormText(out io.StringWriter, heading string, parts []*prepareTurnMemoryFormPart) {
	out.WriteString(heading)
	for _, part := range parts {
		out.WriteString("\n  ")
		out.WriteString(part.Text)
	}
}

// text is the form's reading text. A parts-rendered form builds it each time
// and does not keep it.
func (f *prepareTurnMemoryForm) text() string {
	if f.partsText {
		return prepareTurnRenderMemoryFormText(f.Heading, f.Parts)
	}
	return f.Text
}

// prepareTurnMemoryPartKeyIsIdentity reports parts identified by their key
// across readings (linked current and lifecycle state), not by a
// source-scoped key; see prepareTurnMemorySharedPartIdentity.
func prepareTurnMemoryPartKeyIsIdentity(key string) bool {
	return strings.HasPrefix(key, "@current/") || strings.HasPrefix(key, "@lifecycle/") || strings.HasPrefix(key, "@field_current/")
}

// prepareTurnTemporalParts keeps the temporal part built for each temporal
// context, for one clock. The part depends only on the context's contents
// (keyed with their Go types) and the clock.
type prepareTurnTemporalParts struct {
	mu    sync.Mutex
	parts map[string]*prepareTurnMemoryPart
}

// of returns the time readings of n contexts, nil for an empty context.
func (t *prepareTurnTemporalParts) of(n int, context func(int) map[string]any, clock map[string]any) []*prepareTurnMemoryPart {
	keys := make([]string, n)
	prepareTurnParallelFor(n, func(i int) {
		if len(context(i)) > 0 {
			var key strings.Builder
			prepareTurnWriteTypedKey(&key, context(i))
			keys[i] = key.String()
		}
	})
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.parts == nil {
		t.parts = map[string]*prepareTurnMemoryPart{}
	}
	missing := []int{}
	for i, key := range keys {
		if key != "" && t.parts[key] == nil {
			t.parts[key] = &prepareTurnMemoryPart{}
			missing = append(missing, i)
		}
	}
	prepareTurnParallelFor(len(missing), func(m int) {
		i := missing[m]
		value := mustCompactJSON(buildStoryTimeReading(context(i), clock))
		*t.parts[keys[i]] = prepareTurnMemoryPart{Key: fmt.Sprintf("@temporal/%x", sha256.Sum256([]byte(value))), Label: "source-relative time (last confirmed clock; read only)", Value: value}
	})
	parts := make([]*prepareTurnMemoryPart, n)
	for i, key := range keys {
		if key != "" {
			parts[i] = t.parts[key]
		}
	}
	return parts
}

// prepareTurnWriteTypedKey writes a key that two values share only when they
// hold the same Go types and values: maps by sorted key, slices in order,
// other values with their type and %#v form.
func prepareTurnWriteTypedKey(b *strings.Builder, value any) {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		b.WriteString("map{")
		for _, key := range keys {
			b.WriteString(strconv.Quote(key))
			b.WriteByte(':')
			prepareTurnWriteTypedKey(b, v[key])
			b.WriteByte(',')
		}
		b.WriteByte('}')
	case []any:
		b.WriteString("list[")
		for _, item := range v {
			prepareTurnWriteTypedKey(b, item)
			b.WriteByte(',')
		}
		b.WriteByte(']')
	default:
		fmt.Fprintf(b, "%T:%#v", value, value)
	}
}

// prepareTurnRowCost is the rune fold of a grouped row's rendered text: runes
// so far and the trailing whitespace runes among them. valid is false when it
// was not computed or some piece is not valid UTF-8.
type prepareTurnRowCost struct {
	total, trailing int
	valid           bool
}

func (c *prepareTurnRowCost) add(m prepareTurnTextRunes) bool {
	if !m.valid {
		c.valid = false
		return false
	}
	c.total += m.runes
	if m.trailingSpaces == m.runes {
		c.trailing += m.runes
	} else {
		c.trailing = m.trailingSpaces
	}
	return true
}

// addFormPart adds a part's text as a form shows it, on its own indented line.
func (c *prepareTurnRowCost) addFormPart(m prepareTurnTextRunes) bool {
	return c.add(prepareTurnRowNewline) && c.add(prepareTurnRowIndent) && c.add(m)
}

func (c prepareTurnRowCost) runes() prepareTurnTextRunes {
	return prepareTurnTextRunes{runes: c.total, trailingSpaces: c.trailing, valid: c.valid}
}

// Rows with more parts than this find repeated parts through an index.
const prepareTurnRowPartScanLimit = 16

// hasPart reports whether the row already has a part with this key and text.
// The index is a cache of the row's parts, which never change once the row
// is in the layout.
func (row *prepareTurnMemoryReadingRow) hasPart(part *prepareTurnMemoryFormPart) bool {
	return prepareTurnPartsHave(row.Parts, &row.partIndex, part)
}

// prepareTurnPartsHave reports whether parts has one with this key and text,
// scanning a few parts and otherwise building *index once.
func prepareTurnPartsHave(parts []*prepareTurnMemoryFormPart, index *map[string][]string, part *prepareTurnMemoryFormPart) bool {
	if len(parts) <= prepareTurnRowPartScanLimit {
		for _, existing := range parts {
			if existing.Key == part.Key && existing.Text == part.Text {
				return true
			}
		}
		return false
	}
	if *index == nil {
		*index = make(map[string][]string, len(parts))
		for _, existing := range parts {
			(*index)[existing.Key] = append((*index)[existing.Key], existing.Text)
		}
	}
	for _, text := range (*index)[part.Key] {
		if text == part.Text {
			return true
		}
	}
	return false
}

type prepareTurnTextStorage struct {
	data *byte
	n    int
}

func measurePrepareTurnText(text string) prepareTurnTextRunes {
	if !utf8.ValidString(text) {
		return prepareTurnTextRunes{}
	}
	m := prepareTurnTextRunes{runes: utf8.RuneCountInString(text), valid: true}
	for end := len(text); end > 0; {
		r, size := utf8.DecodeLastRuneInString(text[:end])
		if !unicode.IsSpace(r) {
			break
		}
		m.trailingSpaces++
		end -= size
	}
	return m
}

func (l *prepareTurnMemoryReadingLayout) measure(text string) prepareTurnTextRunes {
	key := prepareTurnTextStorage{unsafe.StringData(text), len(text)}
	if m, ok := l.textRunes[key]; ok {
		return m
	}
	m := measurePrepareTurnText(text)
	if l.textRunes == nil {
		l.textRunes = map[prepareTurnTextStorage]prepareTurnTextRunes{}
	}
	l.textRunes[key] = m
	return m
}

// renderedCost is cost(renderPrepareTurnMemoryRow(row)) for a grouped row,
// computed from rune counts without building the text: the text starts with
// "- ", so strings.TrimSpace removes only its trailing spaces. ok is false
// when some piece is not valid UTF-8, where joined bytes could decode
// differently; the caller then renders the row.
func (l *prepareTurnMemoryReadingLayout) renderedCost(row prepareTurnMemoryReadingRow) (int, bool) {
	cost := l.foldRowCost(row, prepareTurnRowCost{}, 0)
	return cost.renderedCost(len(row.Parts))
}

func (c prepareTurnRowCost) renderedCost(parts int) (int, bool) {
	if parts == 0 {
		return 0, true
	}
	if !c.valid {
		return 0, false
	}
	return 1 + c.total - c.trailing, true
}

var (
	prepareTurnRowDash    = measurePrepareTurnText("- ")
	prepareTurnRowNewline = measurePrepareTurnText("\n")
	prepareTurnRowIndent  = measurePrepareTurnText("  ")
	prepareTurnRowOpen    = measurePrepareTurnText("[")
	prepareTurnRowClose   = measurePrepareTurnText("] ")
)

// foldRowCost folds the row's rendered pieces from part index from on, onto
// from's fold of the pieces before it; from 0 starts with the header.
func (l *prepareTurnMemoryReadingLayout) foldRowCost(row prepareTurnMemoryReadingRow, cost prepareTurnRowCost, from int) prepareTurnRowCost {
	if from == 0 {
		cost = prepareTurnRowCost{valid: true}
		if !cost.add(prepareTurnRowDash) || !cost.add(measurePrepareTurnText(row.Header)) || !cost.add(prepareTurnRowNewline) {
			return cost
		}
	}
	for i := from; i < len(row.Parts); i++ {
		part := row.Parts[i]
		if i > 0 {
			cost.add(prepareTurnRowNewline)
		}
		cost.add(prepareTurnRowIndent)
		if ref := row.partRef(part); ref != "" {
			if !cost.add(prepareTurnRowOpen) || !cost.add(measurePrepareTurnText(ref)) || !cost.add(prepareTurnRowClose) {
				return cost
			}
		}
		if !cost.add(l.measure(part.Text)) {
			return cost
		}
	}
	return cost
}

// addsAtLeast is a lower bound of what a grouped row adds to the layout, found
// without building the row; it stops once the bound is over room. The row's
// parts are distinct. Texts count without their trailing spaces, which the end
// of a row loses, and references are left out.
func (l *prepareTurnMemoryReadingLayout) addsAtLeast(row prepareTurnMemoryReadingRow, previous *prepareTurnMemoryReadingRow, room int) int {
	added := 0
	for _, part := range row.Parts {
		text := l.measure(part.Text)
		if !text.valid {
			return 0
		}
		if text.runes == text.trailingSpaces {
			continue
		}
		if shared := prepareTurnMemorySharedPartIdentity(part); shared.Key != "" && l.isCurrentPart(shared) || previous != nil && previous.hasPart(part) {
			continue
		}
		if added == 0 && previous == nil {
			header := measurePrepareTurnText(row.Header)
			if !header.valid {
				return 0
			}
			added = 1 + prepareTurnRowDash.runes + header.runes // and its line's end
		}
		added += prepareTurnRowNewline.runes + prepareTurnRowIndent.runes + text.runes - text.trailingSpaces
		if added > room {
			break
		}
	}
	return added
}

// partRef is row.partRefs[{part.Key, part.Text}]. A row holds few refs, so a
// direct comparison avoids hashing the part's (long) text for every part.
func (row prepareTurnMemoryReadingRow) partRef(part *prepareTurnMemoryFormPart) string {
	if len(row.partRefs) > 8 {
		return row.partRefs[prepareTurnMemoryPartIdentity{part.Key, part.Text}]
	}
	for key, ref := range row.partRefs {
		if key.Key == part.Key && key.Text == part.Text {
			return ref
		}
	}
	return ""
}

// text is the row's delivered text, rendering it if the preview deferred it.
func (row prepareTurnMemoryReadingRow) text() string {
	if row.renderPending {
		return renderPrepareTurnMemoryRow(row)
	}
	return row.rendered
}

// renderPrepareTurnMemoryRow is the delivered text of a grouped row.
func renderPrepareTurnMemoryRow(row prepareTurnMemoryReadingRow) string {
	lines := []string{}
	for _, part := range row.Parts {
		text := part.Text
		if ref := row.partRef(part); ref != "" {
			text = "[" + ref + "] " + text
		}
		lines = append(lines, "  "+text)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace("- " + row.Header + "\n" + strings.Join(lines, "\n"))
}

type prepareTurnCurrentPartLookup struct {
	known   map[[2]prepareTurnTextStorage]prepareTurnCurrentPartLookupEntry
	version int
}

type prepareTurnCurrentPartLookupEntry struct {
	found   bool
	version int
}

func newPrepareTurnCurrentPartLookup() *prepareTurnCurrentPartLookup {
	return &prepareTurnCurrentPartLookup{known: map[[2]prepareTurnTextStorage]prepareTurnCurrentPartLookupEntry{}}
}

func (l *prepareTurnMemoryReadingLayout) isCurrentPart(shared prepareTurnMemoryPartIdentity) bool {
	lookup := l.currentLookup
	if lookup == nil {
		return l.currentParts[shared]
	}
	key := [2]prepareTurnTextStorage{prepareTurnStorageOf(shared.Key), prepareTurnStorageOf(shared.Text)}
	if entry, ok := lookup.known[key]; ok && (entry.found || entry.version == lookup.version) {
		return entry.found
	}
	found := l.currentParts[shared]
	lookup.known[key] = prepareTurnCurrentPartLookupEntry{found, lookup.version}
	return found
}

// prepareTurnMemoryCandidateRowWithPlain takes the row's plain line, "- "
// followed by the rendered text, when the caller already has it.
func prepareTurnMemoryCandidateRowWithPlain(c prepareTurnPriorityMemoryCandidate, order int, ref, plain string) prepareTurnMemoryReadingRow {
	var parts []*prepareTurnMemoryFormPart
	if c.Minimum != nil {
		parts = prepareTurnMemoryDeliveryParts(c.Minimum.Parts)
	}
	return prepareTurnMemoryCandidateRowWithParts(c, order, ref, plain, parts)
}

// prepareTurnMemoryCandidateRowWithParts takes the delivery parts of
// c.Minimum, which the row only reads.
// prepareTurnMemoryPartsDistinct reports whether no two parts have the same
// key and text.
func prepareTurnMemoryPartsDistinct(parts []*prepareTurnMemoryFormPart) bool {
	var index map[string][]string
	for i, part := range parts {
		if prepareTurnPartsHave(parts[:i], &index, part) {
			return false
		}
		if index != nil {
			index[part.Key] = append(index[part.Key], part.Text)
		}
	}
	return true
}

// prepareTurnLazyFormText is a plan item's minimum context text, rendered when
// the item is encoded. Normal responses omit the field, so most are never
// rendered; text() returns the same string the field held before.
type prepareTurnLazyFormText struct {
	form *prepareTurnMemoryForm
}

func (t prepareTurnLazyFormText) String() string { return t.form.text() }

func (t prepareTurnLazyFormText) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.form.text())
}
