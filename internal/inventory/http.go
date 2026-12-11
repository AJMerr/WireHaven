package inventory

import (
	"encoding/json"
	"log/slog"
	"net/http"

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

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write json", "err", err)
	}
}
