package gateway

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/settings"
)

// Capturing raw client requests (Settings › Privacy): while settings'
// DumpRequests is on, the gateway writes every request to DumpFile as it
// came — the request line, the headers and the body, before a guard takes
// a key off the headers or a translator rewrites the body. It is for
// testing a translation against the bytes a client sends, and for reading
// a client's fingerprint. The file holds clients' keys and prompts, so it
// is off unless asked for, and the download that takes it deletes it.

// dumpName is the file a capture is written to, in magpie's logs folder.
const dumpName = "client-requests.log"

// DumpFile is where a capture is written: a file in magpie's logs folder,
// "" where this computer has none.
func DumpFile() string {
	dir := appdir.Logs()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, dumpName)
}

// dumpSink is the open capture file: opened by a capture's first request,
// closed when the setting goes off or the file is taken.
type dumpSink struct {
	mu sync.Mutex
	f  *os.File
}

var dump dumpSink

// dumpRequests is the gateway's front: while a capture is on, each request
// is written to it whole, then served as before, its body restored.
func dumpRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dump.each(r)
		next.ServeHTTP(w, r)
	})
}

// each writes r to the capture, opening it on the capture's first request
// and closing it once the setting is off. A settings file that can't be
// read is unknown, and captures nothing: a file of keys and prompts is
// not written on a guess.
func (d *dumpSink) each(r *http.Request) {
	s, err := settings.SharedChecked()
	if err != nil || !s.DumpRequests {
		d.close()
		return
	}
	record, err := requestRecord(r)
	if err != nil {
		log.Printf("dump: %s %s: %v", r.Method, r.URL.Path, err)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.f == nil {
		path := DumpFile()
		if path == "" {
			return
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			log.Printf("dump: %v (requests are not dumped)", err)
			return
		}
		// a capture starts a file of its own: what an earlier one left
		// undownloaded goes
		f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			log.Printf("dump: %v (requests are not dumped)", err)
			return
		}
		d.f = f
	}
	if _, err := fmt.Fprintf(d.f, "=== %s from %s\n%s\n\n", time.Now().Format(time.RFC3339Nano), r.RemoteAddr, record); err != nil {
		log.Printf("dump: %v (requests are not dumped)", err)
		d.closeLocked()
	}
}

// close closes the capture's file, if it has one; the next request of a
// capture opens a new one.
func (d *dumpSink) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closeLocked()
}

// closeLocked is close with d.mu held.
func (d *dumpSink) closeLocked() {
	if d.f != nil {
		_ = d.f.Close()
		d.f = nil
	}
}

// TakeDump stops the capture and hands over the file it wrote, renamed so
// a request arriving while it is served opens the capture's path anew and
// leaves this file alone: its path, and how many bytes it holds. The
// caller deletes it once it is served (gui/requestsdump.go). No capture to
// take is os.ErrNotExist.
func TakeDump() (string, int64, error) {
	dump.mu.Lock()
	defer dump.mu.Unlock()
	dump.closeLocked()
	path := DumpFile()
	if path == "" {
		return "", 0, os.ErrNotExist
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	if fi.Size() == 0 {
		return "", 0, os.ErrNotExist
	}
	taken := path + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".part"
	if err := os.Rename(path, taken); err != nil {
		return "", 0, err
	}
	return taken, fi.Size(), nil
}

// DumpSize is how many bytes the capture holds now, 0 when there is none:
// what Settings › Privacy says was captured.
func DumpSize() int64 {
	path := DumpFile()
	if path == "" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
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
