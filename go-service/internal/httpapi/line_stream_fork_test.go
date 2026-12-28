package httpapi

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every line must reach the client when it is written, not when the stream ends.
func TestLineStreamSendsEachLineAtOnce(t *testing.T) {
	for _, encoding := range []string{"", "gzip, deflate, br", "gzip;q=0"} {
		next := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lines, flush, end := lineStream(w, r, w.(http.Flusher))
			defer end()
			for i := range 3 {
				fmt.Fprintf(lines, "%d %s\n", i, strings.Repeat("같은 줄 ", 500))
				if err := flush(); err != nil {
					t.Error(err)
				}
				<-next
			}
		}))
		req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
		req.Header.Set("Accept-Encoding", encoding)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body := io.Reader(resp.Body)
		if packed := resp.Header.Get("Content-Encoding") == "gzip"; packed != strings.HasPrefix(encoding, "gzip,") {
			t.Fatalf("Accept-Encoding %q: packed = %v", encoding, packed)
		} else if packed {
			if body, err = gzip.NewReader(resp.Body); err != nil {
				t.Fatal(err)
			}
		}
		reader := bufio.NewReader(body)
		for i := range 3 {
			line, err := reader.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, fmt.Sprint(i)) {
				t.Fatalf("Accept-Encoding %q: line %d: %v", encoding, i, err)
			}
			next <- struct{}{}
		}
		if rest, err := io.ReadAll(reader); err != nil || len(rest) != 0 {
			t.Fatalf("Accept-Encoding %q: end of stream: %d bytes, %v", encoding, len(rest), err)
		}
		resp.Body.Close()
		server.Close()
	}
}
