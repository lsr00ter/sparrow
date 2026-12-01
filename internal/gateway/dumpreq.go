package gateway

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"
)

// DumpEnv names a file the gateway appends every client request to, as it
// came: the request line, the headers and the body, before a guard takes a
// key off the headers or a translator rewrites the body. It is for testing
// a translation against the bytes a client sends, so it holds clients'
// keys and prompts and is off unless asked for.
const DumpEnv = "MAGPIE_DUMP"

// dumpMu keeps one request's record whole while another is written.
var dumpMu sync.Mutex

// dumpRequests is the gateway's front: with DumpEnv set, each request is
// written to that file whole, then served as before, its body restored.
func dumpRequests(next http.Handler) http.Handler {
	name := os.Getenv(DumpEnv)
	if name == "" {
		return next
	}
	// opened once, so a name that can't be written says so at once rather
	// than on every request
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("dump: %v (requests are not dumped)", err)
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record, err := requestRecord(r)
		if err != nil {
			log.Printf("dump: %s %s: %v", r.Method, r.URL.Path, err)
		} else {
			dumpMu.Lock()
			fmt.Fprintf(f, "=== %s from %s\n%s\n\n", time.Now().Format(time.RFC3339Nano), r.RemoteAddr, record)
			dumpMu.Unlock()
		}
		next.ServeHTTP(w, r)
	})
}

// requestRecord is one request as a client sent it, its body read and put
// back for the handler.
func requestRecord(r *http.Request) ([]byte, error) {
	var body []byte
	if r.Body != nil && r.Body != http.NoBody {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body = b
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	uri := r.RequestURI
	if uri == "" {
		uri = r.URL.RequestURI()
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s %s\r\n", r.Method, uri, r.Proto)
	if r.Host != "" && r.Header.Get("Host") == "" {
		fmt.Fprintf(&b, "Host: %s\r\n", r.Host)
	}
	keys := make([]string, 0, len(r.Header))
	for k := range r.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range r.Header[k] {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	b.Write(body)
	return b.Bytes(), nil
}
