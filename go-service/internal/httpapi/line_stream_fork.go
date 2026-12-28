package httpapi

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
)

// lineStream returns where the lines of a live stream are written, how to send
// what was written so far, and how to end it. The lines go out as gzip to a
// client that takes it: a progress stream repeats the whole view on every
// change, over a megabyte in a long turn, and the proxy in front compresses
// only plain JSON. Response headers must be set before.
func lineStream(w http.ResponseWriter, r *http.Request, flusher http.Flusher) (io.Writer, func() error, func()) {
	w.Header().Add("Vary", "Accept-Encoding")
	if !acceptsGzip(r) {
		return w, func() error { flusher.Flush(); return nil }, func() {}
	}
	w.Header().Set("Content-Encoding", "gzip")
	packed, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	flush := func() error {
		if err := packed.Flush(); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}
	return packed, flush, func() { _ = packed.Close() }
}

func acceptsGzip(r *http.Request) bool {
	for _, item := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, weight, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(item, " ", "")), ";")
		if name == "gzip" {
			return weight != "q=0"
		}
	}
	return false
}
