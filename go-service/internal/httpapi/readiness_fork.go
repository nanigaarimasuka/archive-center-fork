package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// handleReady tells whether the backend can work, and the state of its parts.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	checks := map[string]string{}
	s.checkConfiguration(checks)
	answer := readyResponse{
		BackendInstanceID: s.backendInstanceID(),
		StoreReady:        s.StoreOpenError == nil,
		RuntimeProfile:    string(s.Cfg.RuntimeProfile),
		VectorMode:        string(s.Cfg.VectorMode),
		Mode:              string(s.Cfg.Mode),
		Checks:            checks,
	}
	answer.VectorReady, answer.Degraded = s.checkSessionVectors(r.Context(), checks)
	answer.ReferenceVectorReady, answer.ReferenceVectorDegraded = s.checkReferenceVectors(r.Context(), checks)
	s.checkStoreShadow(checks)

	status := http.StatusOK
	if answer.Ready = s.checkBlockers(answer.VectorReady, checks); !answer.Ready {
		status, answer.Degraded = http.StatusServiceUnavailable, true
	}
	answer.Timestamp = time.Now().UTC().Format(time.RFC3339)
	writeJSON(w, status, answer)
}

func (s *Server) chromaInUse() bool {
	return s.Cfg.ChromaEnabled && strings.TrimSpace(s.Cfg.ChromaEndpoint) != ""
}

func (s *Server) checkConfiguration(checks map[string]string) {
	choose := func(name string, on bool, yes, no string) {
		checks[name] = no
		if on {
			checks[name] = yes
		}
	}
	authority := s.Cfg.StoreMode == config.StoreModeMariaDBAuthority
	checks["store_mode"] = string(s.Cfg.StoreMode)
	checks["runtime_profile"] = string(s.Cfg.RuntimeProfile)
	checks["vector_mode"] = string(s.Cfg.VectorMode)
	checks["store_open_error"] = errorTextOrNone(s.StoreOpenError)
	choose("live_cutover", s.Cfg.IsLiveCutoverAllowed(), "enabled", "disabled")
	choose("mariadb", s.Cfg.Readiness.MariaDBConfigured, "configured", "not_configured")
	choose("mariadb_product_read", s.Cfg.MariaDBProductReadEnabled || authority, "enabled", "disabled")
	choose("mariadb_authority", authority, "enabled", "disabled")
	choose("chromadb", s.Cfg.Readiness.ChromaConfigured, "configured", "not_configured")
	switch {
	case s.Cfg.ChromaEnabled:
		checks["vector_accelerator"] = "chromadb"
		choose("vector_engine_policy", s.Cfg.VectorRequiresEndpoint(), "chromadb_required", "chromadb_optional")
	case s.Cfg.VectorMode == config.VectorModeOff:
		checks["vector_accelerator"], checks["vector_engine_policy"] = "none", "off"
	default:
		checks["vector_accelerator"], checks["vector_engine_policy"] = "mariadb_fallback", "fallback"
	}
}

func errorTextOrNone(err error) string {
	if err == nil {
		return "none"
	}
	return err.Error()
}

// vectorHealthProblem returns what is wrong, or nothing.
func vectorHealthProblem(health vector.HealthSnapshot, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case strings.TrimSpace(health.Status) == "ok" && health.ModelReady:
		return ""
	default:
		return fmt.Sprintf("status=%s model_ready=%t", health.Status, health.ModelReady)
	}
}

// checkSessionVectors looks at the vectors of the chats. Without them the
// backend is degraded if they are optional, and blocked if they are required.
func (s *Server) checkSessionVectors(ctx context.Context, checks map[string]string) (ready, degraded bool) {
	required := s.Cfg.VectorRequiresEndpoint()
	switch {
	case s.indexRecoveryState.Load() == 2:
		checks["chromadb_vector"], checks["chromadb_recovery"] = "recovering", "running"
	case s.chromaInUse() && s.VectorOpenError != nil:
		checks["chromadb_vector"], checks["chromadb_vector_error"] = "open_error", s.VectorOpenError.Error()
		degraded = !required
	case s.chromaInUse():
		if problem := vectorHealthProblem(s.Vector.Health(ctx)); problem == "" {
			checks["chromadb_vector"] = "enabled"
			ready = true
		} else {
			checks["chromadb_vector"], checks["chromadb_vector_error"] = "health_error", problem
			degraded = !required
		}
		switch s.indexRecoveryState.Load() {
		case 1:
			checks["chromadb_recovery"] = "waiting"
			checks["chromadb_recovery_detail"] = "embedding settings required; management remains available"
		case 3:
			checks["chromadb_recovery"] = "failed"
			checks["chromadb_recovery_detail"] = "check diagnostic logs or embedding settings"
		}
	case required:
		checks["chromadb_vector"] = "not_configured"
	case s.Cfg.VectorMode == config.VectorModeOff:
		checks["chromadb_vector"] = "disabled"
	default:
		checks["chromadb_vector"] = "degraded_fallback"
		degraded = true
	}
	return ready, degraded
}

// checkReferenceVectors looks at the vectors of the reference library.
func (s *Server) checkReferenceVectors(ctx context.Context, checks map[string]string) (ready, degraded bool) {
	state, problem := "enabled", "none"
	switch {
	case s.chromaInUse() && s.ReferenceVectorOpenError != nil:
		state, problem = "open_error", s.ReferenceVectorOpenError.Error()
	case s.chromaInUse() && s.ReferenceVector == nil:
		state, problem = "unavailable", "reference vector store is not initialized"
	case s.chromaInUse():
		if found := vectorHealthProblem(s.ReferenceVector.Health(ctx)); found != "" {
			state, problem = "health_error", found
		}
	case s.Cfg.VectorMode == config.VectorModeOff:
		state = "disabled"
	default:
		state, problem = "degraded_fallback", "not_configured"
	}
	checks["reference_chromadb_vector"], checks["reference_chromadb_vector_error"] = state, problem
	return state == "enabled", state != "enabled" && state != "disabled"
}

func (s *Server) checkStoreShadow(checks map[string]string) {
	state, failures, lastError := "not_configured", int64(0), error(nil)
	if reporter, ok := s.Store.(store.ShadowStatusReporter); ok {
		state = "active"
		failures, lastError = reporter.ShadowStatus()
	}
	checks["store_shadow"] = state
	checks["store_shadow_failures"] = strconv.FormatInt(failures, 10)
	checks["store_shadow_last_error"] = errorTextOrNone(lastError)
}

// checkBlockers names what keeps the backend from working. True if nothing does.
func (s *Server) checkBlockers(vectorReady bool, checks map[string]string) bool {
	shadow := s.Cfg.Mode == config.ModeShadow
	switch {
	case s.StoreOpenError != nil:
		checks["ready_blocker"] = "store_open_error"
		return false
	case s.Cfg.VectorRequiresEndpoint() && !vectorReady:
		checks["ready_blocker"] = "required_vector_not_ready"
		return false
	case !shadow && !s.Cfg.IsLiveCutoverAllowed():
		checks["shadow_mode"] = "inactive"
		checks["mode_guard"] = fmt.Sprintf("mode %q requires MariaDB authority and the selected vector policy to be satisfied", s.Cfg.Mode)
		return false
	case shadow:
		checks["shadow_mode"], checks["product_mode"] = "active", "inactive"
	default:
		checks["shadow_mode"], checks["product_mode"] = "inactive", "active"
	}
	return true
}
