package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

const (
	statusSchemaContractVersion          = "status_schema_input.v1"
	statusSchemaRegistryContractVersion  = "status_schema_registry.v1"
	statusSchemaValueContractVersion     = "status_current_value.v1"
	statusSchemaLifecycleContractVersion = "status_lifecycle.v1"
	statusSchemaQueryContractVersion     = "status_query_projection.v1"
	statusSchemaListRoute                = "/status-schema/proposals/{chat_session_id}"
	statusSchemaCreateRoute              = "/status-schema/proposals"
	statusSchemaReviewRoute              = "/status-schema/proposals/{id}/review"
	statusSchemaRegistryListRoute        = "/status-schema/registry/{chat_session_id}"
	statusSchemaRegistryImportRoute      = "/status-schema/registry/from-proposal/{id}"
	statusSchemaValueListRoute           = "/status-schema/values/{chat_session_id}"
	statusSchemaValueWriteRoute          = "/status-schema/values"
	statusSchemaEventListRoute           = "/status-schema/events/{chat_session_id}"
	statusSchemaEventWriteRoute          = "/status-schema/events"
	statusSchemaEffectListRoute          = "/status-schema/effects/{chat_session_id}"
	statusSchemaEffectWriteRoute         = "/status-schema/effects"
	statusSchemaEffectStateRoute         = "/status-schema/effects/{id}/state"
	statusSchemaQueryRoute               = "/status-schema/query"
	statusSchemaProjectionRoute          = "/status-schema/projection/{chat_session_id}"
	statusSchemaMinListLimit             = 1
	statusSchemaDefaultListLimit         = 100
	statusSchemaMaxListLimit             = 1000
)

type statusSchemaProposalResponse struct {
	ID             int64     `json:"id"`
	ChatSessionID  string    `json:"chat_session_id"`
	InputChannel   string    `json:"input_channel"`
	ProposalState  string    `json:"proposal_state"`
	SchemaName     string    `json:"schema_name"`
	RulesetLabel   string    `json:"ruleset_label,omitempty"`
	SchemaJSON     string    `json:"schema_json"`
	ProvenanceJSON string    `json:"provenance_json,omitempty"`
	ReviewNote     string    `json:"review_note,omitempty"`
	Reviewer       string    `json:"reviewer,omitempty"`
	ReviewedAt     time.Time `json:"reviewed_at,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type statusSchemaCounts struct {
	Total         int `json:"total"`
	PendingReview int `json:"pending_review"`
	Approved      int `json:"approved"`
	Rejected      int `json:"rejected"`
	NeedsRevision int `json:"needs_revision"`
}

type statusSchemaTruthBoundary struct {
	ProposalOnly                 bool     `json:"proposal_only"`
	CanonicalStatusWriter        bool     `json:"canonical_status_writer"`
	ReviewRequiredBeforeCanon    bool     `json:"review_required_before_canon"`
	ApprovalRegistersSchema      bool     `json:"approval_registers_schema"`
	CurrentValueWritesAllowed    bool     `json:"current_value_writes_allowed"`
	EffectLifecycleWritesAllowed bool     `json:"effect_lifecycle_writes_allowed"`
	ArbitraryCodeFormulaAllowed  bool     `json:"arbitrary_code_formula_allowed"`
	AcceptedInputChannels        []string `json:"accepted_input_channels"`
	AcceptedReviewStates         []string `json:"accepted_review_states"`
}

type statusSchemaVectorPolicy struct {
	ChromaLinked          bool   `json:"chroma_linked"`
	VectorLane            string `json:"vector_lane"`
	Tier                  string `json:"tier"`
	SourceTable           string `json:"source_table"`
	HydrateRequired       bool   `json:"hydrate_required"`
	CanonicalTruthSource  string `json:"canonical_truth_source"`
	TruthWriter           bool   `json:"truth_writer"`
	IndexPendingProposals bool   `json:"index_pending_proposals"`
	IndexReviewedStates   bool   `json:"index_reviewed_states"`
}

type statusSchemaRegistryPolicy struct {
	CanonicalSchemaRegistry     bool     `json:"canonical_schema_registry"`
	RequiresApprovedProposal    bool     `json:"requires_approved_proposal"`
	CurrentValueWritesAllowed   bool     `json:"current_value_writes_allowed"`
	EffectLifecycleAllowed      bool     `json:"effect_lifecycle_allowed"`
	HardcodedStatusNamesAllowed bool     `json:"hardcoded_status_names_allowed"`
	AcceptedOwnerScopes         []string `json:"accepted_owner_scopes"`
	AcceptedValueKinds          []string `json:"accepted_value_kinds"`
	VectorLane                  string   `json:"vector_lane"`
	VectorTier                  string   `json:"vector_tier"`
	VectorSourceTable           string   `json:"vector_source_table"`
	HydrateRequired             bool     `json:"hydrate_required"`
}

type statusCurrentValuePolicy struct {
	CanonicalCurrentValueWriter bool     `json:"canonical_current_value_writer"`
	RequiresActiveRegistry      bool     `json:"requires_active_registry"`
	EvidenceRequired            bool     `json:"evidence_required"`
	HistoryWritesAllowed        bool     `json:"history_writes_allowed"`
	EffectLifecycleAllowed      bool     `json:"effect_lifecycle_allowed"`
	VectorTruthWriter           bool     `json:"vector_truth_writer"`
	DirectDerivedWritesAllowed  bool     `json:"direct_derived_writes_allowed"`
	AcceptedOwnerScopes         []string `json:"accepted_owner_scopes"`
	AcceptedValueKinds          []string `json:"accepted_value_kinds"`
	CanonicalTruthSource        string   `json:"canonical_truth_source"`
}

type statusLifecyclePolicy struct {
	ChangeEventLedgerWriter      bool     `json:"change_event_ledger_writer"`
	EffectLifecycleWriter        bool     `json:"effect_lifecycle_writer"`
	RequiresActiveRegistry       bool     `json:"requires_active_registry"`
	EvidenceRequired             bool     `json:"evidence_required"`
	RequiresStoryClockForEffects bool     `json:"requires_story_clock_for_effects"`
	CurrentValueMutationAllowed  bool     `json:"current_value_mutation_allowed"`
	VectorTruthWriter            bool     `json:"vector_truth_writer"`
	AcceptedEventKinds           []string `json:"accepted_event_kinds"`
	AcceptedEffectKinds          []string `json:"accepted_effect_kinds"`
	AcceptedEffectStates         []string `json:"accepted_effect_states"`
	CanonicalEventSource         string   `json:"canonical_event_source"`
	CanonicalEffectSource        string   `json:"canonical_effect_source"`
}

type statusQueryProjectionPolicy struct {
	CanonFirstQuery                   bool     `json:"canon_first_query"`
	SemanticMemoryFallbackAsTruth     bool     `json:"semantic_memory_fallback_as_truth"`
	ExternalRuntimeAuthoritySupported bool     `json:"external_runtime_authority_supported"`
	ExternalRuntimeOverridesArchive   bool     `json:"external_runtime_overrides_archive"`
	UnknownStatusCreatesCanon         bool     `json:"unknown_status_creates_canon"`
	UnknownStatusProposalOnly         bool     `json:"unknown_status_proposal_only"`
	VectorTruthWriter                 bool     `json:"vector_truth_writer"`
	AcceptedAuthorityModes            []string `json:"accepted_authority_modes"`
	AcceptedProjectionDensities       []string `json:"accepted_projection_densities"`
	CanonicalValueSource              string   `json:"canonical_value_source"`
	CanonicalEffectSource             string   `json:"canonical_effect_source"`
}

type statusSchemaVectorIndex struct {
	Status         string `json:"status"`
	Attempted      bool   `json:"attempted"`
	Reason         string `json:"reason,omitempty"`
	DocumentID     string `json:"document_id,omitempty"`
	Tier           string `json:"tier,omitempty"`
	SourceTable    string `json:"source_table,omitempty"`
	SourceRowID    string `json:"source_row_id,omitempty"`
	EmbeddingMode  string `json:"embedding_mode,omitempty"`
	EmbeddingModel string `json:"embedding_model,omitempty"`
	DocumentChars  int    `json:"document_chars,omitempty"`
}

type statusSchemaListResponse struct {
	Status          string                         `json:"status"`
	ContractVersion string                         `json:"contract_version"`
	ChatSessionID   string                         `json:"chat_session_id"`
	ProposalState   string                         `json:"proposal_state,omitempty"`
	Proposals       []statusSchemaProposalResponse `json:"proposals"`
	Counts          statusSchemaCounts             `json:"counts"`
	TruthBoundary   statusSchemaTruthBoundary      `json:"truth_boundary"`
	VectorPolicy    statusSchemaVectorPolicy       `json:"vector_policy"`
}

type statusSchemaCreateRequest struct {
	ChatSessionID   string          `json:"chat_session_id"`
	InputChannel    string          `json:"input_channel"`
	SchemaName      string          `json:"schema_name"`
	RulesetLabel    string          `json:"ruleset_label"`
	SchemaJSON      json.RawMessage `json:"schema_json"`
	ProvenanceJSON  json.RawMessage `json:"provenance_json"`
	ClientMeta      map[string]any  `json:"client_meta"`
	VectorEmbedding []float32       `json:"vector_embedding"`
}

type statusSchemaCreateResponse struct {
	Status          string                       `json:"status"`
	ContractVersion string                       `json:"contract_version"`
	Proposal        statusSchemaProposalResponse `json:"proposal"`
	TruthBoundary   statusSchemaTruthBoundary    `json:"truth_boundary"`
	VectorPolicy    statusSchemaVectorPolicy     `json:"vector_policy"`
	VectorIndex     statusSchemaVectorIndex      `json:"vector_index"`
}

type statusSchemaReviewRequest struct {
	ProposalState   string         `json:"proposal_state"`
	State           string         `json:"state"`
	ReviewNote      string         `json:"review_note"`
	Reviewer        string         `json:"reviewer"`
	ClientMeta      map[string]any `json:"client_meta"`
	VectorEmbedding []float32      `json:"vector_embedding"`
}

type statusSchemaRegistryImportRequest struct {
	ClientMeta      map[string]any `json:"client_meta"`
	VectorEmbedding []float32      `json:"vector_embedding"`
}

type statusSchemaRegistryListResponse struct {
	Status          string                         `json:"status"`
	ContractVersion string                         `json:"contract_version"`
	ChatSessionID   string                         `json:"chat_session_id"`
	RegistryState   string                         `json:"registry_state,omitempty"`
	Definitions     []store.StatusSchemaDefinition `json:"definitions"`
	Counts          map[string]int                 `json:"counts"`
	RegistryPolicy  statusSchemaRegistryPolicy     `json:"registry_policy"`
}

type statusSchemaRegistryImportResponse struct {
	Status          string                         `json:"status"`
	ContractVersion string                         `json:"contract_version"`
	Proposal        statusSchemaProposalResponse   `json:"proposal"`
	Definitions     []store.StatusSchemaDefinition `json:"definitions"`
	RegistryPolicy  statusSchemaRegistryPolicy     `json:"registry_policy"`
	VectorIndexes   []statusSchemaVectorIndex      `json:"vector_indexes"`
}

type statusCurrentValueWriteRequest struct {
	ChatSessionID string          `json:"chat_session_id"`
	StatusKey     string          `json:"status_key"`
	OwnerScope    string          `json:"owner_scope"`
	OwnerID       string          `json:"owner_id"`
	OwnerLabel    string          `json:"owner_label"`
	ValueJSON     json.RawMessage `json:"value_json"`
	EvidenceJSON  json.RawMessage `json:"evidence_json"`
	SourceTurn    int             `json:"source_turn"`
}

type statusCurrentValueListResponse struct {
	Status          string                     `json:"status"`
	ContractVersion string                     `json:"contract_version"`
	ChatSessionID   string                     `json:"chat_session_id"`
	Values          []store.StatusCurrentValue `json:"values"`
	Counts          map[string]int             `json:"counts"`
	Policy          statusCurrentValuePolicy   `json:"policy"`
}

type statusCurrentValueWriteResponse struct {
	Status          string                       `json:"status"`
	ContractVersion string                       `json:"contract_version"`
	Definition      store.StatusSchemaDefinition `json:"definition"`
	Value           store.StatusCurrentValue     `json:"value"`
	Policy          statusCurrentValuePolicy     `json:"policy"`
}

type statusChangeEventWriteRequest struct {
	ChatSessionID     string          `json:"chat_session_id"`
	StatusValueID     int64           `json:"status_value_id"`
	StatusKey         string          `json:"status_key"`
	OwnerScope        string          `json:"owner_scope"`
	OwnerID           string          `json:"owner_id"`
	EventKind         string          `json:"event_kind"`
	PreviousValueJSON json.RawMessage `json:"previous_value_json"`
	NewValueJSON      json.RawMessage `json:"new_value_json"`
	EvidenceJSON      json.RawMessage `json:"evidence_json"`
	SourceTurn        int             `json:"source_turn"`
	StoryClockJSON    json.RawMessage `json:"story_clock_json"`
}

type statusChangeEventListResponse struct {
	Status          string                    `json:"status"`
	ContractVersion string                    `json:"contract_version"`
	ChatSessionID   string                    `json:"chat_session_id"`
	Events          []store.StatusChangeEvent `json:"events"`
	Counts          map[string]int            `json:"counts"`
	Policy          statusLifecyclePolicy     `json:"policy"`
}

type statusChangeEventWriteResponse struct {
	Status          string                       `json:"status"`
	ContractVersion string                       `json:"contract_version"`
	Definition      store.StatusSchemaDefinition `json:"definition"`
	Event           store.StatusChangeEvent      `json:"event"`
	Policy          statusLifecyclePolicy        `json:"policy"`
}

type statusEffectWriteRequest struct {
	ChatSessionID      string          `json:"chat_session_id"`
	StatusKey          string          `json:"status_key"`
	OwnerScope         string          `json:"owner_scope"`
	OwnerID            string          `json:"owner_id"`
	EffectKind         string          `json:"effect_kind"`
	EffectLabel        string          `json:"effect_label"`
	EffectPayloadJSON  json.RawMessage `json:"effect_payload_json"`
	EvidenceJSON       json.RawMessage `json:"evidence_json"`
	SourceTurn         int             `json:"source_turn"`
	StartClockJSON     json.RawMessage `json:"start_clock_json"`
	DurationJSON       json.RawMessage `json:"duration_json"`
	ExpiresAtClockJSON json.RawMessage `json:"expires_at_clock_json"`
	EffectState        string          `json:"effect_state"`
}

type statusEffectStateRequest struct {
	EffectState         string          `json:"effect_state"`
	ClearedEvidenceJSON json.RawMessage `json:"cleared_evidence_json"`
	ClearedTurn         int             `json:"cleared_turn"`
}

type statusEffectListResponse struct {
	Status          string                `json:"status"`
	ContractVersion string                `json:"contract_version"`
	ChatSessionID   string                `json:"chat_session_id"`
	Effects         []store.StatusEffect  `json:"effects"`
	Counts          map[string]int        `json:"counts"`
	Policy          statusLifecyclePolicy `json:"policy"`
}

type statusEffectWriteResponse struct {
	Status          string                       `json:"status"`
	ContractVersion string                       `json:"contract_version"`
	Definition      store.StatusSchemaDefinition `json:"definition"`
	Effect          store.StatusEffect           `json:"effect"`
	Policy          statusLifecyclePolicy        `json:"policy"`
}

type statusExternalRuntimeValue struct {
	StatusKey    string          `json:"status_key"`
	OwnerScope   string          `json:"owner_scope"`
	OwnerID      string          `json:"owner_id"`
	ValueJSON    json.RawMessage `json:"value_json"`
	EvidenceJSON json.RawMessage `json:"evidence_json"`
	RuntimeName  string          `json:"runtime_name"`
	UpdatedAt    string          `json:"updated_at"`
}

type statusExternalRuntimeProjection struct {
	StatusKey    string `json:"status_key"`
	OwnerScope   string `json:"owner_scope"`
	OwnerID      string `json:"owner_id"`
	ValueJSON    string `json:"value_json,omitempty"`
	EvidenceJSON string `json:"evidence_json,omitempty"`
	RuntimeName  string `json:"runtime_name,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

type statusQueryRequest struct {
	ChatSessionID     string                       `json:"chat_session_id"`
	QueryText         string                       `json:"query_text"`
	StatusKey         string                       `json:"status_key"`
	CandidateKeys     []string                     `json:"candidate_status_keys"`
	OwnerScope        string                       `json:"owner_scope"`
	OwnerID           string                       `json:"owner_id"`
	AuthorityMode     string                       `json:"authority_mode"`
	ProjectionDensity string                       `json:"projection_density"`
	ExternalValues    []statusExternalRuntimeValue `json:"external_values"`
}

type statusProposalGate struct {
	Required              bool           `json:"required"`
	Reason                string         `json:"reason,omitempty"`
	SuggestedStatusKey    string         `json:"suggested_status_key,omitempty"`
	ProposalOnly          bool           `json:"proposal_only"`
	AutoCanonWriteAllowed bool           `json:"auto_canon_write_allowed"`
	ProposalTemplate      map[string]any `json:"proposal_template,omitempty"`
}

type statusProjectionItem struct {
	Definition      store.StatusSchemaDefinition     `json:"definition"`
	Value           *store.StatusCurrentValue        `json:"value,omitempty"`
	ExternalRuntime *statusExternalRuntimeProjection `json:"external_runtime,omitempty"`
	Effects         []store.StatusEffect             `json:"effects,omitempty"`
	AuthorityMode   string                           `json:"authority_mode"`
	ValueSource     string                           `json:"value_source"`
	Density         string                           `json:"density"`
	ProjectionText  string                           `json:"projection_text"`
}

type statusQueryResponse struct {
	Status          string                         `json:"status"`
	ContractVersion string                         `json:"contract_version"`
	ChatSessionID   string                         `json:"chat_session_id"`
	ResultState     string                         `json:"result_state"`
	Definitions     []store.StatusSchemaDefinition `json:"definitions"`
	Projection      []statusProjectionItem         `json:"projection"`
	ProposalGate    statusProposalGate             `json:"proposal_gate"`
	Policy          statusQueryProjectionPolicy    `json:"policy"`
}

type statusProjectionResponse struct {
	Status          string                      `json:"status"`
	ContractVersion string                      `json:"contract_version"`
	ChatSessionID   string                      `json:"chat_session_id"`
	Density         string                      `json:"density"`
	Projection      []statusProjectionItem      `json:"projection"`
	Counts          map[string]int              `json:"counts"`
	Policy          statusQueryProjectionPolicy `json:"policy"`
}

func (s *Server) registerStatusSchemaRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+statusSchemaListRoute, s.handleStatusSchemaList)
	mux.HandleFunc("POST "+statusSchemaCreateRoute, s.handleStatusSchemaCreate)
	mux.HandleFunc("PATCH "+statusSchemaReviewRoute, s.handleStatusSchemaReview)
	mux.HandleFunc("GET "+statusSchemaRegistryListRoute, s.handleStatusSchemaRegistryList)
	mux.HandleFunc("POST "+statusSchemaRegistryImportRoute, s.handleStatusSchemaRegistryImport)
	mux.HandleFunc("GET "+statusSchemaValueListRoute, s.handleStatusCurrentValueList)
	mux.HandleFunc("POST "+statusSchemaValueWriteRoute, s.handleStatusCurrentValueWrite)
	mux.HandleFunc("GET "+statusSchemaEventListRoute, s.handleStatusChangeEventList)
	mux.HandleFunc("POST "+statusSchemaEventWriteRoute, s.handleStatusChangeEventWrite)
	mux.HandleFunc("GET "+statusSchemaEffectListRoute, s.handleStatusEffectList)
	mux.HandleFunc("POST "+statusSchemaEffectWriteRoute, s.handleStatusEffectWrite)
	mux.HandleFunc("PATCH "+statusSchemaEffectStateRoute, s.handleStatusEffectState)
	mux.HandleFunc("POST "+statusSchemaQueryRoute, s.handleStatusQuery)
	mux.HandleFunc("GET "+statusSchemaProjectionRoute, s.handleStatusProjection)
}

// statusRowsOf lists rows. A store without them has none.
func statusRowsOf[S, T any](s *Server, list func(S) ([]T, error)) ([]T, error) {
	st, ok := s.Store.(S)
	if !ok {
		return []T{}, nil
	}
	rows, err := list(st)
	if errors.Is(err, store.ErrNotEnabled) {
		return []T{}, nil
	}
	return nonNilSlice(rows), err
}

// statusStoreOf is the part of the store a route writes to. Without it the
// request is answered here.
func statusStoreOf[S any](s *Server, w http.ResponseWriter, what string) (S, bool) {
	st, ok := s.Store.(S)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "store_unavailable", what+" is not available")
	}
	return st, ok
}

// writeStatusStoreError answers with an error of the store named by what.
func writeStatusStoreError(w http.ResponseWriter, err error, what, missing string) {
	switch {
	case errors.Is(err, store.ErrNotEnabled):
		writeError(w, http.StatusServiceUnavailable, "store_unavailable", what+" is not enabled")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", missing+" not found")
	default:
		writeError(w, http.StatusInternalServerError, "store_error", err.Error())
	}
}

// writeStatusRequestError answers why a value, event or effect was not taken.
func writeStatusRequestError(w http.ResponseWriter, err error) {
	var failed statusRegistryError
	switch {
	case !errors.As(err, &failed):
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusBadRequest, "status_schema_not_found", "active status schema definition not found")
	default:
		writeStatusStoreError(w, failed.error, statusRegistryStoreName, "")
	}
}

const (
	statusProposalStoreName  = "status schema proposal store"
	statusRegistryStoreName  = "status schema registry store"
	statusValueStoreName     = "status current value store"
	statusLifecycleStoreName = "status lifecycle store"
)

// readStatusBody reads the JSON of a request, or answers that it is none.
func readStatusBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	return true
}

func statusPathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "valid id is required")
		return 0, false
	}
	return id, true
}

// statusListQuery is what every list can be narrowed by.
type statusListQuery struct {
	sid, ownerScope, ownerID, statusKey string
	limit                               int
}

func readStatusListQuery(w http.ResponseWriter, r *http.Request) (statusListQuery, bool) {
	values := r.URL.Query()
	query := statusListQuery{
		sid:       strings.TrimSpace(r.PathValue("chat_session_id")),
		ownerID:   strings.TrimSpace(values.Get("owner_id")),
		statusKey: strings.TrimSpace(values.Get("status_key")),
		limit:     statusSchemaBoundedLimit(values.Get("limit"), statusSchemaDefaultListLimit, statusSchemaMinListLimit, statusSchemaMaxListLimit),
	}
	err := errors.New("chat_session_id is required")
	if query.sid != "" {
		query.ownerScope, err = statusSchemaOptionalOwnerScope(values.Get("owner_scope"))
	}
	if err == nil && query.statusKey != "" && !statusSchemaValidKey(query.statusKey) {
		err = errors.New("status_key is invalid")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
	}
	return query, err == nil
}

func (s *Server) handleStatusSchemaList(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	state, err := statusSchemaNormalizeOptionalProposalState(firstNonEmptyQuery(r, "proposal_state", "state"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	proposals, err := statusRowsOf(s, func(st store.StatusSchemaProposalStore) ([]store.StatusSchemaProposal, error) {
		return st.ListStatusSchemaProposals(r.Context(), query.sid, state, query.limit)
	})
	if err != nil {
		writeStatusStoreError(w, err, statusProposalStoreName, "proposals")
		return
	}
	resp := statusSchemaListResponse{
		Status:          "ok",
		ContractVersion: statusSchemaContractVersion,
		ChatSessionID:   query.sid,
		ProposalState:   state,
		Proposals:       make([]statusSchemaProposalResponse, 0, len(proposals)),
		Counts:          statusSchemaCounts{Total: len(proposals)},
		TruthBoundary:   statusSchemaTruthBoundaryValue(),
		VectorPolicy:    statusSchemaVectorPolicyValue(),
	}
	for _, proposal := range proposals {
		resp.Proposals = append(resp.Proposals, statusSchemaProposalFromStore(proposal))
		switch proposal.ProposalState {
		case "pending_review":
			resp.Counts.PendingReview++
		case "approved":
			resp.Counts.Approved++
		case "rejected":
			resp.Counts.Rejected++
		case "needs_revision":
			resp.Counts.NeedsRevision++
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleStatusSchemaCreate(w http.ResponseWriter, r *http.Request) {
	ps, ok := statusStoreOf[store.StatusSchemaProposalStore](s, w, statusProposalStoreName)
	if !ok {
		return
	}
	var req statusSchemaCreateRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	proposal, err := statusSchemaProposalFromCreateRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	saved, err := ps.SaveStatusSchemaProposal(r.Context(), proposal)
	if err != nil {
		writeStatusStoreError(w, err, statusProposalStoreName, "status schema proposal")
		return
	}
	writeJSON(w, http.StatusCreated, statusSchemaCreateResponse{
		Status:          "ok",
		ContractVersion: statusSchemaContractVersion,
		Proposal:        statusSchemaProposalFromStore(saved),
		TruthBoundary:   statusSchemaTruthBoundaryValue(),
		VectorPolicy:    statusSchemaVectorPolicyValue(),
		VectorIndex:     s.indexStatusSchemaProposal(r.Context(), saved, req.ClientMeta, req.VectorEmbedding),
	})
}

func (s *Server) handleStatusSchemaReview(w http.ResponseWriter, r *http.Request) {
	ps, ok := statusStoreOf[store.StatusSchemaProposalStore](s, w, statusProposalStoreName)
	if !ok {
		return
	}
	id, ok := statusPathID(w, r)
	if !ok {
		return
	}
	var req statusSchemaReviewRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	state, err := statusSchemaNormalizeReviewState(firstNonEmptyStringLocal(req.ProposalState, req.State))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	if err := ps.UpdateStatusSchemaProposalReview(r.Context(), id, state, req.ReviewNote, req.Reviewer); err != nil {
		writeStatusStoreError(w, err, statusProposalStoreName, "status schema proposal")
		return
	}
	// The review is saved; without the proposal only its search text stays old.
	var vectorIndex statusSchemaVectorIndex
	if proposal, err := ps.GetStatusSchemaProposal(r.Context(), id); err == nil {
		vectorIndex = s.indexStatusSchemaProposal(r.Context(), proposal, req.ClientMeta, req.VectorEmbedding)
	} else if errors.Is(err, store.ErrNotFound) {
		vectorIndex = statusSchemaVectorIndex{Status: "skipped", Reason: "proposal_not_found_after_review"}
	} else {
		vectorIndex = statusSchemaVectorIndex{Status: "skipped", Reason: "proposal_reload_error: " + err.Error()}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"contract_version": statusSchemaContractVersion,
		"id":               id,
		"proposal_state":   state,
		"truth_boundary":   statusSchemaTruthBoundaryValue(),
		"vector_policy":    statusSchemaVectorPolicyValue(),
		"vector_index":     vectorIndex,
	})
}

func (s *Server) statusDefinitions(r *http.Request, sid, state string, limit int) ([]store.StatusSchemaDefinition, error) {
	return statusRowsOf(s, func(st store.StatusSchemaRegistryStore) ([]store.StatusSchemaDefinition, error) {
		return st.ListStatusSchemaDefinitions(r.Context(), sid, state, limit)
	})
}

func (s *Server) handleStatusSchemaRegistryList(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	state, err := statusSchemaNormalizeOptionalRegistryState(firstNonEmptyQuery(r, "registry_state", "state"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	definitions, err := s.statusDefinitions(r, query.sid, state, query.limit)
	if err != nil {
		writeStatusStoreError(w, err, statusRegistryStoreName, "definitions")
		return
	}
	writeJSON(w, http.StatusOK, statusSchemaRegistryListResponse{
		Status:          "ok",
		ContractVersion: statusSchemaRegistryContractVersion,
		ChatSessionID:   query.sid,
		RegistryState:   state,
		Definitions:     definitions,
		Counts:          statusSchemaRegistryCounts(definitions),
		RegistryPolicy:  statusSchemaRegistryPolicyValue(),
	})
}

func (s *Server) handleStatusSchemaRegistryImport(w http.ResponseWriter, r *http.Request) {
	proposalStore, ok := statusStoreOf[store.StatusSchemaProposalStore](s, w, statusProposalStoreName)
	if !ok {
		return
	}
	registry, ok := statusStoreOf[store.StatusSchemaRegistryStore](s, w, statusRegistryStoreName)
	if !ok {
		return
	}
	id, ok := statusPathID(w, r)
	if !ok {
		return
	}
	var req statusSchemaRegistryImportRequest
	// Everything in the body is optional, and so is the body.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	proposal, err := proposalStore.GetStatusSchemaProposal(r.Context(), id)
	if err != nil {
		writeStatusStoreError(w, err, statusProposalStoreName, "status schema proposal")
		return
	}
	definitions, err := statusSchemaDefinitionsFromApprovedProposal(proposal)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_schema_proposal", err.Error())
		return
	}
	saved, err := registry.SaveStatusSchemaDefinitions(r.Context(), definitions)
	if err != nil {
		writeStatusStoreError(w, err, statusRegistryStoreName, "status schema proposal")
		return
	}
	indexes := make([]statusSchemaVectorIndex, 0, len(saved))
	for _, definition := range saved {
		indexes = append(indexes, s.indexStatusSchemaDefinition(r.Context(), definition, req.ClientMeta, req.VectorEmbedding))
	}
	writeJSON(w, http.StatusCreated, statusSchemaRegistryImportResponse{
		Status:          "ok",
		ContractVersion: statusSchemaRegistryContractVersion,
		Proposal:        statusSchemaProposalFromStore(proposal),
		Definitions:     saved,
		RegistryPolicy:  statusSchemaRegistryPolicyValue(),
		VectorIndexes:   indexes,
	})
}

func (s *Server) handleStatusCurrentValueList(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	values, err := s.statusCurrentValues(r.Context(), query)
	if err != nil {
		writeStatusStoreError(w, err, statusValueStoreName, "values")
		return
	}
	writeJSON(w, http.StatusOK, statusCurrentValueListResponse{
		Status:          "ok",
		ContractVersion: statusSchemaValueContractVersion,
		ChatSessionID:   query.sid,
		Values:          values,
		Counts:          statusCurrentValueCounts(values),
		Policy:          statusCurrentValuePolicyValue(),
	})
}

func (s *Server) handleStatusCurrentValueWrite(w http.ResponseWriter, r *http.Request) {
	registry, ok := statusStoreOf[store.StatusSchemaRegistryStore](s, w, statusRegistryStoreName)
	if !ok {
		return
	}
	valueStore, ok := statusStoreOf[store.StatusCurrentValueStore](s, w, statusValueStoreName)
	if !ok {
		return
	}
	var req statusCurrentValueWriteRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	definition, value, err := statusCurrentValueFromWriteRequest(r.Context(), registry, req)
	if err != nil {
		writeStatusRequestError(w, err)
		return
	}
	saved, err := valueStore.SaveStatusCurrentValue(r.Context(), value)
	if err != nil {
		writeStatusStoreError(w, err, statusValueStoreName, "status value")
		return
	}
	writeJSON(w, http.StatusCreated, statusCurrentValueWriteResponse{
		Status:          "ok",
		ContractVersion: statusSchemaValueContractVersion,
		Definition:      definition,
		Value:           saved,
		Policy:          statusCurrentValuePolicyValue(),
	})
}

func (s *Server) handleStatusChangeEventList(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	events, err := statusRowsOf(s, func(st store.StatusLifecycleStore) ([]store.StatusChangeEvent, error) {
		return st.ListStatusChangeEvents(r.Context(), query.sid, query.ownerScope, query.ownerID, query.statusKey, query.limit)
	})
	if err != nil {
		writeStatusStoreError(w, err, statusLifecycleStoreName, "events")
		return
	}
	writeJSON(w, http.StatusOK, statusChangeEventListResponse{
		Status:          "ok",
		ContractVersion: statusSchemaLifecycleContractVersion,
		ChatSessionID:   query.sid,
		Events:          events,
		Counts:          statusChangeEventCounts(events),
		Policy:          statusLifecyclePolicyValue(),
	})
}

func (s *Server) handleStatusChangeEventWrite(w http.ResponseWriter, r *http.Request) {
	registry, ok := statusStoreOf[store.StatusSchemaRegistryStore](s, w, statusRegistryStoreName)
	if !ok {
		return
	}
	lifecycle, ok := statusStoreOf[store.StatusLifecycleStore](s, w, statusLifecycleStoreName)
	if !ok {
		return
	}
	var req statusChangeEventWriteRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	definition, event, err := statusChangeEventFromWriteRequest(r.Context(), registry, req)
	if err != nil {
		writeStatusRequestError(w, err)
		return
	}
	saved, err := lifecycle.SaveStatusChangeEvent(r.Context(), event)
	if err != nil {
		writeStatusStoreError(w, err, statusLifecycleStoreName, "status event")
		return
	}
	writeJSON(w, http.StatusCreated, statusChangeEventWriteResponse{
		Status:          "ok",
		ContractVersion: statusSchemaLifecycleContractVersion,
		Definition:      definition,
		Event:           saved,
		Policy:          statusLifecyclePolicyValue(),
	})
}

func (s *Server) handleStatusEffectList(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	effectState, err := statusNormalizeOptionalEffectState(r.URL.Query().Get("effect_state"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	effects, err := s.statusEffects(r.Context(), query, effectState)
	if err != nil {
		writeStatusStoreError(w, err, statusLifecycleStoreName, "effects")
		return
	}
	writeJSON(w, http.StatusOK, statusEffectListResponse{
		Status:          "ok",
		ContractVersion: statusSchemaLifecycleContractVersion,
		ChatSessionID:   query.sid,
		Effects:         effects,
		Counts:          statusEffectCounts(effects),
		Policy:          statusLifecyclePolicyValue(),
	})
}

func (s *Server) handleStatusEffectWrite(w http.ResponseWriter, r *http.Request) {
	registry, ok := statusStoreOf[store.StatusSchemaRegistryStore](s, w, statusRegistryStoreName)
	if !ok {
		return
	}
	lifecycle, ok := statusStoreOf[store.StatusLifecycleStore](s, w, statusLifecycleStoreName)
	if !ok {
		return
	}
	var req statusEffectWriteRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	definition, effect, err := statusEffectFromWriteRequest(r.Context(), registry, req)
	if err != nil {
		writeStatusRequestError(w, err)
		return
	}
	saved, err := lifecycle.SaveStatusEffect(r.Context(), effect)
	if err != nil {
		writeStatusStoreError(w, err, statusLifecycleStoreName, "status effect")
		return
	}
	writeJSON(w, http.StatusCreated, statusEffectWriteResponse{
		Status:          "ok",
		ContractVersion: statusSchemaLifecycleContractVersion,
		Definition:      definition,
		Effect:          saved,
		Policy:          statusLifecyclePolicyValue(),
	})
}

func (s *Server) handleStatusEffectState(w http.ResponseWriter, r *http.Request) {
	lifecycle, ok := statusStoreOf[store.StatusLifecycleStore](s, w, statusLifecycleStoreName)
	if !ok {
		return
	}
	id, ok := statusPathID(w, r)
	if !ok {
		return
	}
	var req statusEffectStateRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	state, evidenceJSON, err := statusEffectStateUpdateFromRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	if err := lifecycle.UpdateStatusEffectState(r.Context(), id, state, evidenceJSON, req.ClearedTurn); err != nil {
		writeStatusStoreError(w, err, statusLifecycleStoreName, "status effect")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"contract_version": statusSchemaLifecycleContractVersion,
		"id":               id,
		"effect_state":     state,
		"policy":           statusLifecyclePolicyValue(),
	})
}

func (s *Server) handleStatusQuery(w http.ResponseWriter, r *http.Request) {
	var req statusQueryRequest
	if !readStatusBody(w, r, &req) {
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "chat_session_id is required")
		return
	}
	ownerScope, err := statusSchemaOptionalOwnerScope(req.OwnerScope)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	req.OwnerScope = ownerScope
	req.StatusKey = strings.TrimSpace(req.StatusKey)
	if req.StatusKey != "" && !statusSchemaValidKey(req.StatusKey) {
		writeError(w, http.StatusBadRequest, CodeMissingParam, "status_key is invalid")
		return
	}
	authorityMode, err := statusNormalizeAuthorityMode(req.AuthorityMode)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	density, err := statusNormalizeProjectionDensity(firstNonEmptyStringLocal(req.ProjectionDensity, "full"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	registry, ok := s.Store.(store.StatusSchemaRegistryStore)
	var definitions []store.StatusSchemaDefinition
	if ok {
		definitions, err = registry.ListStatusSchemaDefinitions(r.Context(), sid, "active", statusSchemaMaxListLimit)
	}
	if !ok || errors.Is(err, store.ErrNotEnabled) {
		writeJSON(w, http.StatusOK, statusQueryProposalGateResponse(sid, req, "registry_unavailable"))
		return
	}
	if err != nil {
		writeStatusStoreError(w, err, statusRegistryStoreName, "definitions")
		return
	}
	matches := statusMatchDefinitions(definitions, req.StatusKey, req.CandidateKeys, req.QueryText, req.OwnerScope)
	if len(matches) == 0 {
		writeJSON(w, http.StatusOK, statusQueryProposalGateResponse(sid, req, "status_schema_not_registered"))
		return
	}
	query := statusListQuery{sid: sid, ownerScope: ownerScope, ownerID: strings.TrimSpace(req.OwnerID), statusKey: req.StatusKey, limit: statusSchemaMaxListLimit}
	projection, err := s.buildStatusProjection(r.Context(), query, matches, authorityMode, density, req.ExternalValues, true)
	if err != nil {
		writeStatusStoreError(w, err, statusValueStoreName, "values")
		return
	}
	writeJSON(w, http.StatusOK, statusQueryResponse{
		Status:          "ok",
		ContractVersion: statusSchemaQueryContractVersion,
		ChatSessionID:   sid,
		ResultState:     statusQueryResultState(projection),
		Definitions:     matches,
		Projection:      projection,
		ProposalGate:    statusProposalGate{Required: false, ProposalOnly: true, AutoCanonWriteAllowed: false},
		Policy:          statusQueryProjectionPolicyValue(),
	})
}

func (s *Server) handleStatusProjection(w http.ResponseWriter, r *http.Request) {
	query, ok := readStatusListQuery(w, r)
	if !ok {
		return
	}
	density, err := statusNormalizeProjectionDensity(r.URL.Query().Get("density"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	authorityMode, err := statusNormalizeAuthorityMode(r.URL.Query().Get("authority_mode"))
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeMissingParam, err.Error())
		return
	}
	query.limit = statusSchemaMaxListLimit
	projection := []statusProjectionItem{}
	definitions, err := s.statusDefinitions(r, query.sid, "active", query.limit)
	if err == nil {
		matches := statusFilterDefinitions(definitions, query.statusKey, query.ownerScope)
		projection, err = s.buildStatusProjection(r.Context(), query, matches, authorityMode, density, nil, false)
	}
	if err != nil {
		writeStatusStoreError(w, err, statusRegistryStoreName, "values")
		return
	}
	writeJSON(w, http.StatusOK, statusProjectionResponse{
		Status:          "ok",
		ContractVersion: statusSchemaQueryContractVersion,
		ChatSessionID:   query.sid,
		Density:         density,
		Projection:      projection,
		Counts:          statusProjectionCounts(projection),
		Policy:          statusQueryProjectionPolicyValue(),
	})
}
