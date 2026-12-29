package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Every saved state of a character holds its whole profile, and a profile
// lists every observation made so far. Written out in full, the same
// observations filled 300 MB after 1,800 turns, 2 MB of it distinct.
//
// So the larger objects and runs of list items in a profile are stored once per session in
// character_state_parts, and a state holds a mark in their place. The store
// takes parts out when it writes and puts them back when it reads: the text
// read is the text written, byte for byte, and nothing outside the store sees
// a mark. A state without marks is read as it is.

const (
	// An object of this size becomes a part. A larger one is searched for
	// parts inside it, so that a list may grow without being stored again.
	characterPartMinBytes = 160
	characterPartMaxBytes = 4096

	// Of a longer list, each full run of this many items becomes one part.
	// Items are added at the end, so the runs before it stay the same.
	characterPartListRun = 16

	characterPartQueryRows  = 500
	characterPartInsertRows = 200
)

// characterPartKept comes before the edits a user made to a character's voice.
// preserveLegacyCharacterManualEditsSQL copies them, so they hold no marks.
const characterPartKept = `"manual_overrides":`

// A mark is markStart, the part's hash and markEnd.
const (
	characterPartMarkStart = `{"$part":"`
	characterPartMarkEnd   = `"}`
	characterPartHashBytes = 32
)

func characterPartHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:characterPartHashBytes/2])
}

// eachCharacterPartMark calls found with the position and the hash of every
// mark in a text.
func eachCharacterPartMark(text string, found func(at int, hash string)) {
	for from := 0; ; {
		at := strings.Index(text[from:], characterPartMarkStart)
		if at < 0 {
			return
		}
		at += from
		from = at + len(characterPartMarkStart)
		if end := from + characterPartHashBytes; strings.HasPrefix(text[min(end, len(text)):], characterPartMarkEnd) {
			found(at, text[from:end])
			from = end + len(characterPartMarkEnd)
		}
	}
}

const characterPartMarkBytes = len(characterPartMarkStart) + characterPartHashBytes + len(characterPartMarkEnd)

// jsonSpan is an object or a list inside a JSON text.
type jsonSpan struct {
	start, end int
	commas     []int // between the items of a list
	inner      []*jsonSpan
}

// jsonSpans finds the outermost value of a JSON text and what is inside it.
// It returns nil for a text without one or with brackets that do not match.
func jsonSpans(text string) *jsonSpan {
	var root *jsonSpan
	var open []*jsonSpan
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
			if i >= len(text) {
				return nil
			}
		case ',':
			if len(open) > 0 && text[open[len(open)-1].start] == '[' {
				list := open[len(open)-1]
				list.commas = append(list.commas, i)
			}
		case '{', '[':
			span := &jsonSpan{start: i}
			if len(open) > 0 {
				outer := open[len(open)-1]
				outer.inner = append(outer.inner, span)
			} else if root != nil {
				return nil
			} else {
				root = span
			}
			open = append(open, span)
		case '}', ']':
			if len(open) == 0 || text[open[len(open)-1].start] != text[i]-2 { // '[' and '{' come two before their ends
				return nil
			}
			open[len(open)-1].end = i + 1
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		return nil
	}
	return root
}

// takeOutCharacterParts replaces the parts of a JSON text by marks and hands
// each part to keep.
func takeOutCharacterParts(text string, keep func(hash, content string)) string {
	if len(text) < characterPartMinBytes {
		return text
	}
	root := jsonSpans(text)
	if root == nil {
		return text
	}
	var out strings.Builder
	written := 0
	takeOut := func(start, end int) {
		content := text[start:end]
		hash := characterPartHash(content)
		keep(hash, content)
		out.WriteString(text[written:start])
		out.WriteString(characterPartMarkStart + hash + characterPartMarkEnd)
		written = end
	}
	var visit func(span *jsonSpan)
	visitInner := func(span *jsonSpan) {
		start := span.start + 1
		for run := characterPartListRun - 1; run < len(span.commas); run += characterPartListRun {
			if end := span.commas[run]; end-start >= characterPartMinBytes {
				takeOut(start, end)
			}
			start = span.commas[run] + 1
		}
		for _, inner := range span.inner {
			if inner.start >= written {
				visit(inner)
			}
		}
	}
	visit = func(span *jsonSpan) {
		switch size := span.end - span.start; {
		case size < characterPartMinBytes:
		case size <= characterPartMaxBytes && len(span.commas) < characterPartListRun:
			takeOut(span.start, span.end)
		default:
			visitInner(span)
		}
	}
	for _, field := range root.inner {
		if strings.HasSuffix(text[:field.start], characterPartKept) {
			continue
		}
		visitInner(field)
	}
	if written == 0 {
		return text
	}
	out.WriteString(text[written:])
	return out.String()
}

// characterStateParts reads the parts of one session, each at most once.
type characterStateParts struct {
	db      mariaQueryer
	session string
	known   map[string]string
}

func newCharacterStateParts(db mariaQueryer, chatSessionID string) *characterStateParts {
	return &characterStateParts{db: db, session: chatSessionID, known: map[string]string{}}
}

// putBack replaces the marks in the texts by their parts.
func (p *characterStateParts) putBack(ctx context.Context, texts ...*string) error {
	missing := []string{}
	for _, text := range texts {
		eachCharacterPartMark(*text, func(_ int, hash string) {
			if _, known := p.known[hash]; !known {
				hash = strings.Clone(hash)
				p.known[hash] = ""
				missing = append(missing, hash)
			}
		})
	}
	if err := p.read(ctx, missing); err != nil {
		return err
	}
	for _, text := range texts {
		size, unknown := len(*text), ""
		eachCharacterPartMark(*text, func(_ int, hash string) {
			content := p.known[hash]
			if content == "" {
				unknown = hash
			}
			size += len(content) - characterPartMarkBytes
		})
		if unknown != "" {
			return fmt.Errorf("character state part %s is missing", unknown)
		}
		if size == len(*text) {
			continue // no marks: a part is longer than its mark
		}
		var out strings.Builder
		out.Grow(size)
		written := 0
		eachCharacterPartMark(*text, func(at int, hash string) {
			out.WriteString((*text)[written:at])
			out.WriteString(p.known[hash])
			written = at + characterPartMarkBytes
		})
		out.WriteString((*text)[written:])
		*text = out.String()
	}
	return nil
}

func (p *characterStateParts) read(ctx context.Context, hashes []string) error {
	for len(hashes) > 0 {
		batch := hashes[:min(len(hashes), characterPartQueryRows)]
		hashes = hashes[len(batch):]
		err := queryRows(ctx, p.db, func(row rowScanner) error {
			var hash, content string
			err := row.Scan(&hash, &content)
			p.known[hash] = content
			return err
		}, `SELECT part_hash, content FROM character_state_parts WHERE chat_session_id = ? AND part_hash IN `+placeholders(len(batch)),
			characterPartArgs(p.session, batch)...)
		if err != nil {
			return fmt.Errorf("character state parts: %w", err)
		}
	}
	return nil
}

// putBackStates restores the profiles of states that were just read.
func (p *characterStateParts) putBackStates(ctx context.Context, states []CharacterState) error {
	texts := make([]*string, 0, 3*len(states))
	for i := range states {
		texts = append(texts, characterPartTexts(&states[i])...)
	}
	return p.putBack(ctx, texts...)
}

// characterPartTexts are the texts of a state that may hold marks.
func characterPartTexts(state *CharacterState) []*string {
	return []*string{&state.PersonalityJSON, &state.SpeechStyleJSON, &state.FieldProvenanceJSON}
}

func sameCharacterPartTexts(a, b CharacterState) bool {
	return a.PersonalityJSON == b.PersonalityJSON && a.SpeechStyleJSON == b.SpeechStyleJSON && a.FieldProvenanceJSON == b.FieldProvenanceJSON
}

const characterStateTable = "character_states"

// characterPartColumns are the columns of those texts.
var characterPartColumns = []string{"personality_json", "speech_style_json", "field_provenance_json"}

// putBackValues restores the columns of one row.
func (p *characterStateParts) putBackValues(ctx context.Context, values []sql.NullString) error {
	texts := make([]*string, len(values))
	for i := range values {
		texts[i] = &values[i].String
	}
	return p.putBack(ctx, texts...)
}

// characterPartsTx is a transaction that parts are written in.
type characterPartsTx interface {
	mariaQueryer
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// takeOutCharacterPartsTx moves the parts of the texts into their table and
// leaves marks. The texts must be written in the same transaction: the parts
// found or added stay locked until then, so a delete of the session cannot
// remove them in between.
func takeOutCharacterPartsTx(ctx context.Context, tx characterPartsTx, chatSessionID string, texts ...*string) error {
	parts := map[string]string{}
	hashes := []string{}
	for _, text := range texts {
		*text = takeOutCharacterParts(*text, func(hash, content string) {
			if _, exists := parts[hash]; !exists {
				parts[hash] = content
				hashes = append(hashes, hash)
			}
		})
	}
	for rest := hashes; len(rest) > 0; {
		batch := rest[:min(len(rest), characterPartQueryRows)]
		rest = rest[len(batch):]
		err := queryRows(ctx, tx, func(row rowScanner) error {
			var hash string
			err := row.Scan(&hash)
			delete(parts, hash)
			return err
		}, `SELECT part_hash FROM character_state_parts WHERE chat_session_id = ? AND part_hash IN `+placeholders(len(batch))+` LOCK IN SHARE MODE`,
			characterPartArgs(chatSessionID, batch)...)
		if err != nil {
			return fmt.Errorf("character state parts: %w", err)
		}
	}
	args := []any{}
	flush := func() error {
		if len(args) == 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO character_state_parts (chat_session_id, part_hash, content) VALUES (?, ?, ?)`+
			strings.Repeat(", (?, ?, ?)", len(args)/3-1)+` ON DUPLICATE KEY UPDATE part_hash = VALUES(part_hash)`, args...)
		args = args[:0]
		if err != nil {
			return fmt.Errorf("character state parts: %w", err)
		}
		return nil
	}
	for _, hash := range hashes {
		content, isNew := parts[hash]
		if !isNew {
			continue
		}
		if args = append(args, chatSessionID, hash, content); len(args) == 3*characterPartInsertRows {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// dropCharacterStatePartsTx removes the parts of a session without states.
func dropCharacterStatePartsTx(ctx context.Context, tx characterPartsTx, chatSessionID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM character_state_parts WHERE chat_session_id = ?
		AND NOT EXISTS (SELECT 1 FROM character_states state WHERE state.chat_session_id = ?)`, chatSessionID, chatSessionID)
	return err
}

func characterPartArgs(chatSessionID string, hashes []string) []any {
	args := make([]any, 0, len(hashes)+1)
	args = append(args, chatSessionID)
	for _, hash := range hashes {
		args = append(args, hash)
	}
	return args
}

// putBackCopiedCharacterParts restores the rows that a session copy read.
func putBackCopiedCharacterParts(ctx context.Context, tx *sql.Tx, table, chatSessionID string, rows []sessionMigrationRow) error {
	if table != characterStateTable {
		return nil
	}
	parts := newCharacterStateParts(tx, chatSessionID)
	for _, row := range rows {
		for _, column := range characterPartColumns {
			cell := row.Values[column]
			if !cell.Valid {
				continue
			}
			if err := parts.putBack(ctx, &cell.Text); err != nil {
				return err
			}
			row.Values[column] = cell
		}
	}
	return nil
}

// takeOutCopiedCharacterParts returns the rows as a session copy stores them.
// The given rows keep their full text, which the copy compares afterwards.
func takeOutCopiedCharacterParts(ctx context.Context, tx *sql.Tx, table string, rows []sessionMigrationPreparedRow) ([]sessionMigrationPreparedRow, error) {
	if table != characterStateTable {
		return rows, nil
	}
	stored := make([]sessionMigrationPreparedRow, len(rows))
	for i, row := range rows {
		cells := maps.Clone(row.target.Values)
		texts := make([]string, len(characterPartColumns))
		at := make([]*string, len(texts))
		for j, column := range characterPartColumns {
			texts[j], at[j] = cells[column].Text, &texts[j]
		}
		if err := takeOutCharacterPartsTx(ctx, tx, cells["chat_session_id"].Text, at...); err != nil {
			return nil, err
		}
		for j, column := range characterPartColumns {
			if cell, exists := cells[column]; exists {
				cell.Text = texts[j]
				cells[column] = cell
			}
		}
		row.target.Values = cells
		stored[i] = row
	}
	return stored, nil
}

// storedCharacterTextUpdate turns an update of find and replace, which holds
// full texts, into one of the stored texts. It returns false when the row no
// longer holds what the update expects.
func storedCharacterTextUpdate(ctx context.Context, tx *sql.Tx, chatSessionID string, update MemoryTextUpdate) (MemoryTextUpdate, bool, error) {
	chatSessionID = strings.TrimSpace(chatSessionID)
	names := sortedMemoryTextKeys(update.Before)
	table, _ := MemoryTextTableByName(update.Table)
	writable := memoryTextWritable(table)
	if len(names) == 0 || slices.ContainsFunc(names, func(name string) bool { return !writable[name] }) {
		return update, true, nil // refused by memoryTextUpdateSQL, or free of conditions
	}
	stored := make([]string, len(names))
	targets := make([]any, len(names))
	selected := make([]string, len(names))
	for i, name := range names {
		targets[i] = &stored[i]
		selected[i] = "COALESCE(CAST(" + name + " AS CHAR), '')"
	}
	err := tx.QueryRowContext(ctx, "SELECT "+strings.Join(selected, ", ")+" FROM character_states WHERE id = ? AND chat_session_id = ? FOR UPDATE",
		update.ID, chatSessionID).Scan(targets...)
	if errors.Is(err, sql.ErrNoRows) {
		return update, false, nil
	}
	if err != nil {
		return update, false, err
	}
	full := slices.Clone(stored)
	texts := make([]*string, len(full))
	for i := range full {
		texts[i] = &full[i]
	}
	if err := newCharacterStateParts(tx, chatSessionID).putBack(ctx, texts...); err != nil {
		return update, false, err
	}
	before, after := map[string]string{}, maps.Clone(update.After)
	for i, name := range names {
		if full[i] != update.Before[name] {
			return update, false, nil
		}
		before[name] = stored[i]
	}
	for _, name := range characterPartColumns {
		if text, changed := after[name]; changed {
			if err := takeOutCharacterPartsTx(ctx, tx, chatSessionID, &text); err != nil {
				return update, false, err
			}
			after[name] = text
		}
	}
	update.Before, update.After = before, after
	return update, true, nil
}

// CharacterStatePartsMaintainer rewrites stored states between the full form
// and the one with parts.
type CharacterStatePartsMaintainer interface {
	// RewriteCharacterStates rewrites up to limit states with an id above
	// afterID, with parts or, for a version that does not know them, in full.
	// It returns the last id it looked at, 0 when there are no more states.
	RewriteCharacterStates(ctx context.Context, afterID int64, limit int, withParts bool) (lastID int64, rewritten int, err error)
}

var _ CharacterStatePartsMaintainer = (*mariadbStore)(nil)

func (m *mariadbStore) RewriteCharacterStates(ctx context.Context, afterID int64, limit int, withParts bool) (int64, int, error) {
	if err := m.ensureDB(); err != nil {
		return 0, 0, err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	states := []CharacterState{}
	err = queryRows(ctx, tx, func(row rowScanner) error {
		var state CharacterState
		err := row.Scan(&state.ID, &state.ChatSessionID, &state.PersonalityJSON, &state.SpeechStyleJSON, &state.FieldProvenanceJSON)
		states = append(states, state)
		return err
	}, `SELECT id, chat_session_id, COALESCE(personality_json, ''), COALESCE(speech_style_json, ''), COALESCE(field_provenance_json, '')
		FROM character_states WHERE id > ? ORDER BY id LIMIT ? FOR UPDATE`, afterID, limit)
	if err != nil || len(states) == 0 {
		return 0, 0, err
	}
	rewritten := 0
	for _, stored := range states {
		full := stored
		if err := newCharacterStateParts(tx, full.ChatSessionID).putBack(ctx, characterPartTexts(&full)...); err != nil {
			return 0, 0, fmt.Errorf("state %d: %w", full.ID, err)
		}
		next := full
		if withParts {
			if err := takeOutCharacterPartsTx(ctx, tx, next.ChatSessionID, characterPartTexts(&next)...); err != nil {
				return 0, 0, fmt.Errorf("state %d: %w", next.ID, err)
			}
			again := next
			if err := newCharacterStateParts(tx, again.ChatSessionID).putBack(ctx, characterPartTexts(&again)...); err != nil {
				return 0, 0, fmt.Errorf("state %d: %w", next.ID, err)
			}
			if !sameCharacterPartTexts(again, full) {
				return 0, 0, fmt.Errorf("state %d would not be read back as it was", next.ID)
			}
		}
		if sameCharacterPartTexts(next, stored) {
			continue
		}
		// updated_at would otherwise move, and it orders what is recalled.
		if _, err := tx.ExecContext(ctx, `UPDATE character_states SET personality_json = IF(personality_json IS NULL, NULL, ?),
			speech_style_json = IF(speech_style_json IS NULL, NULL, ?), field_provenance_json = IF(field_provenance_json IS NULL, NULL, ?),
			updated_at = updated_at WHERE id = ?`, next.PersonalityJSON, next.SpeechStyleJSON, next.FieldProvenanceJSON, next.ID); err != nil {
			return 0, 0, err
		}
		rewritten++
	}
	return states[len(states)-1].ID, rewritten, tx.Commit()
}
