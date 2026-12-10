package inventory

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/ajmerr/wirehaven/internal/facts"
)

const maxFactsBytes = 1 << 20

// HandleRegister receives facts from an agent on the LAN.
func (inv *Inventory) HandleRegister(w http.ResponseWriter, r *http.Request) {
	var f facts.Host
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFactsBytes)).Decode(&f); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h, err := inv.Register(r.Context(), f)
	if err != nil {
		slog.Error("register host", "mac", f.BootMAC, "err", err)
		http.Error(w, "cannot register host", http.StatusBadRequest)
		return
	}
	slog.Info("host registered", "id", h.ID, "mac", h.BootMAC, "remote", r.RemoteAddr)
	writeJSON(w, h)
}

func (inv *Inventory) HandleList(w http.ResponseWriter, r *http.Request) {
	hosts, err := inv.List(r.Context())
	if err != nil {
		slog.Error("list hosts", "err", err)
		http.Error(w, "cannot list hosts", http.StatusInternalServerError)
		return
	}
	writeJSON(w, hosts)
}

// HandleEvents streams a server-sent event each time the host list changes.
func (inv *Inventory) HandleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	changes, unsubscribe := inv.Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-changes:
			fmt.Fprint(w, "event: hosts\ndata: changed\n\n")
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
		}
		flusher.Flush()
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write json", "err", err)
	}
}
