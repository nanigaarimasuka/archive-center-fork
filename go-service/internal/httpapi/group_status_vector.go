package httpapi

import (
	"context"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
	archvector "github.com/risulongmemory/archive-center-go/internal/vector"
)

func (s *Server) indexStatusSchemaProposal(ctx context.Context, proposal store.StatusSchemaProposal, clientMeta map[string]any, explicitVector []float32) statusSchemaVectorIndex {
	return s.indexStatusDocument(ctx, archvector.VectorDocument{
		ID: statusSchemaVectorDocumentID(proposal), Embedding: explicitVector, Tier: "status_schema_proposal", ChatSessionID: proposal.ChatSessionID,
		SourceTable: "status_schema_proposals", SourceRowID: strconv.FormatInt(proposal.ID, 10), SchemaVersion: statusSchemaContractVersion, DocumentText: statusSchemaVectorDocumentText(proposal),
	}, clientMeta, "proposal_row_not_persisted", "status_schema_vector", "chroma_document_vector", "schema_embedding")
}

func (s *Server) indexStatusSchemaDefinition(ctx context.Context, definition store.StatusSchemaDefinition, clientMeta map[string]any, explicitVector []float32) statusSchemaVectorIndex {
	return s.indexStatusDocument(ctx, archvector.VectorDocument{
		ID: statusSchemaDefinitionVectorDocumentID(definition), Embedding: explicitVector, Tier: "status_schema_definition", ChatSessionID: definition.ChatSessionID,
		SourceTable: "status_schema_registry", SourceRowID: strconv.FormatInt(definition.ID, 10), SchemaVersion: statusSchemaRegistryContractVersion, DocumentText: statusSchemaDefinitionVectorDocumentText(definition),
	}, clientMeta, "registry_row_not_persisted", "status_registry_vector", "status_schema_vector", "schema_embedding")
}

// indexStatusDocument makes a document searchable. Its vector is the one it
// has, one of clientMeta under vectorKeys, or a new one.
func (s *Server) indexStatusDocument(ctx context.Context, doc archvector.VectorDocument, clientMeta map[string]any, notPersisted string, vectorKeys ...string) statusSchemaVectorIndex {
	out := statusSchemaVectorIndex{Status: "skipped", DocumentID: doc.ID, Tier: doc.Tier, SourceTable: doc.SourceTable, SourceRowID: doc.SourceRowID}
	switch {
	case doc.ID == "" || strings.TrimSpace(doc.ChatSessionID) == "":
		out.Reason = notPersisted
	case s.Vector == nil:
		out.Reason = "vector_not_configured"
	case strings.TrimSpace(s.Cfg.ChromaEndpoint) == "":
		out.Reason = "chroma_endpoint_not_configured"
	}
	if out.Reason != "" {
		return out
	}
	out.DocumentChars = len([]rune(doc.DocumentText))
	if len(doc.Embedding) > 0 {
		out.EmbeddingMode = "request_vector"
	}
	for _, key := range vectorKeys {
		if len(doc.Embedding) > 0 {
			break
		}
		doc.Embedding, out.EmbeddingMode = clientMetaFloat32Vector(clientMeta, key), "client_meta:"+key
	}
	if len(doc.Embedding) == 0 {
		out.EmbeddingMode = ""
		cfg := s.completeTurnExtractionConfig(clientMeta).Embedder
		if !cfg.hasConfig() {
			out.Reason = "missing_embedding_config"
			return out
		}
		embeddingJSON, model, err := callEmbedding(ctx, cfg, doc.DocumentText)
		if err != nil {
			out.Status, out.Attempted, out.Reason = "failed", true, "embedding_error: "+err.Error()
			return out
		}
		doc.Embedding = parseFloat32JSONList(embeddingJSON)
		out.EmbeddingMode, out.EmbeddingModel = "backend_embedding", model
	}
	if len(doc.Embedding) == 0 {
		out.Reason = "empty_embedding"
		return out
	}
	out.Attempted = true
	if err := s.Vector.Upsert(ctx, doc.ChatSessionID, []archvector.VectorDocument{doc}); err != nil {
		out.Status, out.Reason = "failed", "vector_upsert_error: "+err.Error()
		return out
	}
	out.Status = "ok"
	return out
}

func statusSchemaVectorDocumentID(proposal store.StatusSchemaProposal) string {
	if proposal.ID <= 0 {
		return ""
	}
	return "status_schema_proposal:" + strings.TrimSpace(proposal.ChatSessionID) + ":" + strconv.FormatInt(proposal.ID, 10)
}

func statusSchemaVectorDocumentText(proposal store.StatusSchemaProposal) string {
	parts := []string{
		"Archive Center status schema proposal",
		"schema_name: " + strings.TrimSpace(proposal.SchemaName),
		"ruleset_label: " + strings.TrimSpace(proposal.RulesetLabel),
		"input_channel: " + strings.TrimSpace(proposal.InputChannel),
		"proposal_state: " + strings.TrimSpace(proposal.ProposalState),
		"schema_json:",
		strings.TrimSpace(proposal.SchemaJSON),
	}
	if provenance := strings.TrimSpace(proposal.ProvenanceJSON); provenance != "" {
		parts = append(parts, "provenance_json:", provenance)
	}
	if note := strings.TrimSpace(proposal.ReviewNote); note != "" {
		parts = append(parts, "review_note:", note)
	}
	if reviewer := strings.TrimSpace(proposal.Reviewer); reviewer != "" {
		parts = append(parts, "reviewer: "+reviewer)
	}
	return strings.Join(parts, "\n")
}

func statusSchemaDefinitionVectorDocumentID(definition store.StatusSchemaDefinition) string {
	if definition.ID <= 0 {
		return ""
	}
	return "status_schema_definition:" + strings.TrimSpace(definition.ChatSessionID) + ":" + strconv.FormatInt(definition.ID, 10)
}

func statusSchemaDefinitionVectorDocumentText(definition store.StatusSchemaDefinition) string {
	parts := []string{
		"Archive Center status schema definition",
		"schema_name: " + strings.TrimSpace(definition.SchemaName),
		"ruleset_label: " + strings.TrimSpace(definition.RulesetLabel),
		"status_key: " + strings.TrimSpace(definition.StatusKey),
		"label: " + strings.TrimSpace(definition.Label),
		"owner_scope: " + strings.TrimSpace(definition.OwnerScope),
		"value_kind: " + strings.TrimSpace(definition.ValueKind),
		"registry_state: " + strings.TrimSpace(definition.RegistryState),
	}
	if definition.BoundsJSON != "" {
		parts = append(parts, "bounds_json:", definition.BoundsJSON)
	}
	if definition.OptionsJSON != "" {
		parts = append(parts, "options_json:", definition.OptionsJSON)
	}
	if definition.DefaultValueJSON != "" {
		parts = append(parts, "default_value_json:", definition.DefaultValueJSON)
	}
	return strings.Join(parts, "\n")
}
