package gui

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/gateway"
)

// Settings › Privacy's Capture raw client requests: the file the gateway
// writes while it is on, handed over whole and then deleted from this
// computer (gateway/dumpreq.go). The file holds clients' keys and prompts,
// which is why it goes once it is taken, and why the row says so before
// the button is pressed.
func requestsDumpRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/requests-dump/info", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-store")
		writeJSON(rw, map[string]any{"bytes": gateway.DumpSize()})
	})
	mux.HandleFunc("GET /api/requests-dump", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-store")
		path, size, err := gateway.TakeDump()
		if err != nil {
			http.Error(rw, "nothing has been captured", http.StatusNotFound)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			log.Printf("requests dump: %v", err)
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rw.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		rw.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "magpie-requests-"+time.Now().Format("20060102-150405")+".log"))
		if _, err := io.Copy(rw, f); err != nil {
			// the download broke: the file stays under the name TakeDump
			// gave it, rather than a capture going for nothing
			log.Printf("requests dump: %v", err)
			return
		}
		if err := os.Remove(path); err != nil {
			log.Printf("requests dump: %v", err)
		}
	})
}
