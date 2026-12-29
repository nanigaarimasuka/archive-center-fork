package main

// forkSchemaStatements are the schema changes this fork adds. They run after
// every other statement and can be repeated.
func forkSchemaStatements() []string {
	return []string{
		// Objects that many states of a character repeat; see
		// internal/store/character_state_parts_fork.go.
		`CREATE TABLE IF NOT EXISTS character_state_parts (
			chat_session_id VARCHAR(255) NOT NULL,
			part_hash CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
			content LONGTEXT COMPRESSED NOT NULL,
			PRIMARY KEY (chat_session_id, part_hash)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		// The existing lookup index has the namespace between the session and
		// the name, so finding a name in any namespace read all names of the
		// session: 6 ms a name with 8,000 of them, 0.5 ms with this index.
		"ALTER TABLE entity_identity_surfaces ADD INDEX IF NOT EXISTS idx_entity_surface_name (chat_session_id(120), normalized_surface(120))",
		// A session normalize asks for the entries about one turn at a time;
		// without the target it read 10,000 of them, 20 MB, for every turn.
		"ALTER TABLE audit_logs ADD INDEX IF NOT EXISTS idx_session_event_target (chat_session_id, event_type, target_id)",
		// Every saved state change first asks whether its turn's source led to
		// it before; that read all 11,000 events of a long session, 47 ms.
		"ALTER TABLE status_change_events ADD INDEX IF NOT EXISTS idx_status_event_turn (chat_session_id, source_turn)",
	}
}
