package httpapi

import "github.com/risulongmemory/archive-center-go/internal/store"

// narrativeThreadReading is a pending thread with the fields a resolution is
// matched on already read, so several resolutions in one turn do not parse
// every thread's metadata again.
type narrativeThreadReading struct {
	thread       store.PendingThread
	lifecycleKey string
	names        []string
}

func readNarrativeThreads(threads map[string]store.PendingThread) []narrativeThreadReading {
	out := make([]narrativeThreadReading, 0, len(threads))
	for _, thread := range threads {
		metadata := parseJSONMap(thread.HookMetadataJSON)
		reading := narrativeThreadReading{thread: thread, lifecycleKey: normalizeNarrativeLifecycleKey(stringFromMap(metadata, "lifecycle_key"))}
		// Names decide only when the thread has no lifecycle key.
		if reading.lifecycleKey == "" {
			for _, name := range []string{thread.Title, thread.Description, stringFromMap(metadata, "subject"), stringFromMap(metadata, "title")} {
				reading.names = append(reading.names, normalizeArtifactDedupeText(name))
			}
		}
		out = append(out, reading)
	}
	return out
}

// resolvedBy tells whether a resolution with this key or subject closes the
// thread. A key matches only the same key; a subject only a keyless thread.
func (reading narrativeThreadReading) resolvedBy(key, subject string) bool {
	if key != "" {
		return key == reading.lifecycleKey
	}
	if subject == "" || reading.lifecycleKey != "" {
		return false
	}
	normalized := normalizeArtifactDedupeText(subject)
	for _, name := range reading.names {
		if name == normalized {
			return true
		}
	}
	return false
}
