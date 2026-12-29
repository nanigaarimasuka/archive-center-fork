package httpapi

import (
	"errors"
	"net/http"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// writeExplorerEditError answers an edit that was not saved.
func writeExplorerEditError(w http.ResponseWriter, endpoint string, err error) {
	switch {
	case errors.Is(err, store.ErrNotEnabled):
		writeShadowGuard(w, endpoint)
	case errors.Is(err, store.ErrNotFound): // Deleted since it was shown.
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
	default:
		writeInternalError(w, err.Error())
	}
}
