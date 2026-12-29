package store

import (
	"context"
	"errors"
	"strings"
)

// surfaceIdentity is an identity that is known by a name, and the one that a
// review joined it to, if any.
type surfaceIdentity struct {
	source, target         ResolvedEntityIdentity
	sourceTurn, targetTurn int
	surfaceKind            string
}

// identityCandidate is an identity a name may stand for.
type identityCandidate struct {
	ResolvedEntityIdentity
	sourceTurn int
	joined     bool // reached through a review, which may lead on to another identity
}

// comesBefore orders candidates: the one seen first, then by id.
func (c identityCandidate) comesBefore(other identityCandidate) bool {
	return c.sourceTurn < other.sourceTurn || c.sourceTurn == other.sourceTurn && c.StableEntityID < other.StableEntityID
}

// identityCandidates holds one candidate for each identity and namespace.
type identityCandidates map[[2]string]identityCandidate

func (c identityCandidates) add(candidate identityCandidate) {
	key := [2]string{candidate.StableEntityID, candidate.IdentityNamespace}
	current, exists := c[key]
	if !exists || candidate.comesBefore(current) {
		c[key] = candidate
	} else if candidate.joined {
		current.joined = true
		c[key] = current
	}
}

func (c identityCandidates) first() identityCandidate {
	var first identityCandidate
	for _, candidate := range c {
		if first.StableEntityID == "" || candidate.comesBefore(first) {
			first = candidate
		}
	}
	return first
}

// readUniqueActiveEntityIdentityBySurface finds the identity a name stands
// for. Several identities are ambiguous, unless all of them are shown by the
// same name: then it is the one seen first.
func (m *mariadbStore) readUniqueActiveEntityIdentityBySurface(ctx context.Context, chatSessionID, normalizedSurface string) (ResolvedEntityIdentity, error) {
	found, err := m.identitiesBySurface(ctx, chatSessionID, normalizedSurface)
	if err != nil {
		return ResolvedEntityIdentity{}, err
	}
	named := identityCandidates{}
	shown := map[[3]string]bool{} // what the identities are shown as
	shownByName := true
	for _, item := range found {
		candidate := item.candidate()
		if candidate.StableEntityID == "" || candidate.IdentityNamespace == "" || candidate.EntityKind == "" {
			continue
		}
		named.add(candidate)
		if strings.TrimSpace(item.surfaceKind) == "display_name" {
			shown[[3]string{candidate.IdentityNamespace, candidate.EntityKind, candidate.CanonicalLabel}] = true
		} else {
			shownByName = false
		}
	}
	roots := identityCandidates{}
	for _, candidate := range named {
		if candidate.joined {
			if candidate, err = m.canonicalRoot(ctx, chatSessionID, candidate); err != nil {
				return ResolvedEntityIdentity{}, err
			}
		}
		roots.add(candidate)
	}
	switch {
	case len(roots) == 0:
		return ResolvedEntityIdentity{}, ErrNotFound
	case len(roots) == 1 || shownByName && len(shown) == 1:
		return roots.first().ResolvedEntityIdentity, nil
	default:
		return ResolvedEntityIdentity{}, ErrReviewedEntityIdentityAmbiguous
	}
}

func (s surfaceIdentity) candidate() identityCandidate {
	candidate := identityCandidate{ResolvedEntityIdentity: s.source, sourceTurn: s.sourceTurn}
	if strings.TrimSpace(s.target.StableEntityID) != "" {
		candidate = identityCandidate{ResolvedEntityIdentity: s.target, sourceTurn: s.targetTurn, joined: true}
	}
	candidate.StableEntityID = strings.TrimSpace(candidate.StableEntityID)
	candidate.IdentityNamespace = strings.TrimSpace(candidate.IdentityNamespace)
	candidate.EntityKind = strings.TrimSpace(candidate.EntityKind)
	candidate.CanonicalLabel = strings.TrimSpace(candidate.CanonicalLabel)
	return candidate
}

// canonicalRoot follows the reviews from an identity to the last one.
func (m *mariadbStore) canonicalRoot(ctx context.Context, chatSessionID string, candidate identityCandidate) (identityCandidate, error) {
	rootID, err := m.ResolveReviewedCanonicalEntityID(ctx, chatSessionID, candidate.StableEntityID)
	if errors.Is(err, ErrNotFound) || err == nil && strings.TrimSpace(rootID) == "" {
		return candidate, nil // it is the last one itself
	}
	if err != nil {
		return candidate, err
	}
	root, err := m.getActiveEntityIdentity(ctx, chatSessionID, rootID)
	if err != nil {
		return candidate, err
	}
	candidate.ResolvedEntityIdentity = ResolvedEntityIdentity{
		StableEntityID: root.StableEntityID, IdentityNamespace: root.IdentityNamespace,
		EntityKind: root.EntityKind, CanonicalLabel: root.CanonicalLabel,
	}
	candidate.sourceTurn = root.SourceTurn
	return candidate, nil
}

func (m *mariadbStore) identitiesBySurface(ctx context.Context, chatSessionID, normalizedSurface string) ([]surfaceIdentity, error) {
	all := []surfaceIdentity{}
	// STRAIGHT_JOIN reads the few rows with this name first. Left to itself the
	// optimizer starts from every identity of the session, which took five times
	// as long per name on a session with thousands of identities.
	err := queryRows(ctx, m.identityReader(ctx), func(row rowScanner) error {
		var found surfaceIdentity
		err := row.Scan(
			&found.source.StableEntityID, &found.surfaceKind, &found.source.IdentityNamespace, &found.source.EntityKind, &found.source.CanonicalLabel, &found.sourceTurn,
			&found.target.StableEntityID, &found.target.IdentityNamespace, &found.target.EntityKind, &found.target.CanonicalLabel, &found.targetTurn,
		)
		all = append(all, found)
		return err
	}, `
		SELECT STRAIGHT_JOIN
			surface.stable_entity_id,
			surface.surface_kind,
			source_identity.identity_namespace,
			source_identity.entity_kind,
			source_identity.canonical_label,
			source_identity.source_turn,
			COALESCE(identity_link.target_entity_id, ''),
			COALESCE(canonical_target.identity_namespace, ''),
			COALESCE(canonical_target.entity_kind, ''),
			COALESCE(canonical_target.canonical_label, ''),
			COALESCE(canonical_target.source_turn, 0)
		FROM entity_identity_surfaces surface
		JOIN entity_identities source_identity
		  ON source_identity.chat_session_id = surface.chat_session_id
		 AND source_identity.stable_entity_id = surface.stable_entity_id
		 AND source_identity.lifecycle_state = 'active'
		 AND source_identity.review_state IN ('source_observed', 'reviewed')
		JOIN memory_source_revisions source_revision
		  ON source_revision.chat_session_id = surface.chat_session_id
		 AND source_revision.source_revision = surface.source_revision
		 AND source_revision.lifecycle_state = 'active'
		LEFT JOIN entity_identity_links identity_link
		  ON identity_link.chat_session_id = surface.chat_session_id
		 AND identity_link.source_entity_id = surface.stable_entity_id
		 AND identity_link.target_entity_id <> identity_link.source_entity_id
		 AND identity_link.link_kind = ?
		 AND identity_link.link_state = ?
		LEFT JOIN entity_identities canonical_target
		  ON canonical_target.chat_session_id = identity_link.chat_session_id
		 AND canonical_target.stable_entity_id = identity_link.target_entity_id
		 AND canonical_target.lifecycle_state = 'active'
		 AND canonical_target.review_state IN (?, ?)
		LEFT JOIN memory_source_revisions canonical_revision
		  ON canonical_revision.chat_session_id = canonical_target.chat_session_id
		 AND canonical_revision.source_revision = canonical_target.source_revision
		 AND canonical_revision.lifecycle_state = 'active'
		WHERE surface.chat_session_id = ?
		  AND surface.normalized_surface = ?
		  AND surface.surface_scope IN (?, ?)
		  AND surface.review_state = 'source_observed'
		  AND (identity_link.target_entity_id IS NULL OR canonical_revision.source_revision IS NOT NULL)
		ORDER BY surface.stable_entity_id ASC, identity_link.target_entity_id ASC
	`, EntityIdentityLinkKindCanonicalEquivalence, EntityIdentityLinkStateReviewed,
		EntityIdentityReviewStateSourceObserved, EntityIdentityReviewStateReviewed,
		chatSessionID, normalizedSurface, EntityIdentitySurfaceScope39, EntityIdentitySurfaceScopeCurrent)
	return all, err
}
