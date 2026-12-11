package deploy

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ajmerr/wirehaven/internal/inventory"
	"github.com/ajmerr/wirehaven/internal/plan"
)

const (
	maxEventBytes = 1 << 20
	maxLineLength = 2000
)

var (
	hostnamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	timezonePattern = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)
	localePattern   = regexp.MustCompile(`^[A-Za-z0-9_.@-]+$`)
	keymapPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	diskPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

type queueRequest struct {
	Hostname string `json:"hostname"`
	Disk     string `json:"disk"`
	Timezone string `json:"timezone"`
	Locale   string `json:"locale"`
	Keymap   string `json:"keymap"`
	Username string `json:"username"`
	Password string `json:"password"`
	// The admin retypes these to confirm which machine and disk get erased.
	ConfirmHostname string `json:"confirm_hostname"`
	ConfirmDisk     string `json:"confirm_disk"`
}

// spec validates the request against the host's reported disks.
func (q queueRequest) spec(host inventory.Host) (Spec, error) {
	switch {
	case !hostnamePattern.MatchString(q.Hostname):
		return Spec{}, errors.New("hostname must be 1–63 lowercase letters, digits or hyphens, not starting or ending with a hyphen")
	case !usernamePattern.MatchString(q.Username) || q.Username == "root":
		return Spec{}, errors.New("username must start with a lowercase letter or underscore, use only lowercase letters, digits, underscores or hyphens, and not be root")
	case q.Password == "" || len(q.Password) > 256:
		return Spec{}, errors.New("password is required")
	case !timezonePattern.MatchString(q.Timezone):
		return Spec{}, errors.New("timezone is not a valid zone name")
	case !localePattern.MatchString(q.Locale):
		return Spec{}, errors.New("locale is not a valid locale name")
	case !keymapPattern.MatchString(q.Keymap):
		return Spec{}, errors.New("keymap is not a valid keymap name")
	case q.ConfirmHostname != q.Hostname:
		return Spec{}, errors.New("the confirmation hostname doesn't match")
	}

	var disk plan.Disk
	for _, d := range host.Facts.Disks {
		if d.Name == q.Disk && diskPattern.MatchString(d.Name) {
			disk = plan.Disk{Name: d.Name, Serial: d.Serial, SizeBytes: d.SizeBytes}
		}
	}
	if disk.Name == "" {
		return Spec{}, fmt.Errorf("the host reported no disk named %q", q.Disk)
	}
	if q.ConfirmDisk != cmp.Or(disk.Serial, disk.Name) {
		return Spec{}, errors.New("the confirmation disk serial doesn't match")
	}

	hash, err := hashPassword(q.Password)
	if err != nil {
		return Spec{}, err
	}
	return Spec{
		Hostname: q.Hostname,
		Mode:     plan.ModeFresh,
		Disk:     disk,
		Timezone: q.Timezone,
		Locale:   q.Locale,
		Keymap:   q.Keymap,
		User:     plan.User{Name: q.Username, PasswordHash: hash, Admin: true},
	}, nil
}

func (s *Service) HandleQueue(w http.ResponseWriter, r *http.Request) {
	hostID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid host id", http.StatusBadRequest)
		return
	}
	host, err := s.hosts.ByID(r.Context(), hostID)
	if errors.Is(err, inventory.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		internalError(w, "look up host", err)
		return
	}
	var q queueRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&q); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	spec, err := q.spec(host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	d, err := s.queue(r.Context(), hostID, spec)
	if errors.Is(err, ErrActive) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		internalError(w, "queue deployment", err)
		return
	}
	slog.Info("deployment queued", "id", d.ID, "host", hostID, "hostname", spec.Hostname, "disk", spec.Disk.Name)
	writeJSON(w, d)
}

func (s *Service) HandleCancel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid deployment id", http.StatusBadRequest)
		return
	}
	switch err := s.Cancel(r.Context(), id); {
	case errors.Is(err, ErrNotFound):
		http.Error(w, "no queued or running deployment with that id", http.StatusNotFound)
	case err != nil:
		internalError(w, "cancel deployment", err)
	default:
		slog.Info("deployment cancelled", "id", id)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) HandleLatest(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Latest(r.Context())
	if err != nil {
		internalError(w, "list deployments", err)
		return
	}
	writeJSON(w, ds)
}

func (s *Service) HandleLog(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid deployment id", http.StatusBadRequest)
		return
	}
	after := int64(-1)
	if v := r.URL.Query().Get("after"); v != "" {
		if after, err = strconv.ParseInt(v, 10, 64); err != nil {
			http.Error(w, "invalid after", http.StatusBadRequest)
			return
		}
	}
	lines, err := s.Log(r.Context(), id, after)
	if err != nil {
		internalError(w, "read deployment log", err)
		return
	}
	writeJSON(w, lines)
}

// HandlePlan serves the agent its plan on the LAN.
func (s *Service) HandlePlan(w http.ResponseWriter, r *http.Request) {
	id, token, ok := agentAuth(r)
	if !ok {
		http.Error(w, ErrDenied.Error(), http.StatusForbidden)
		return
	}
	p, err := s.Plan(r.Context(), id, token)
	if errors.Is(err, ErrDenied) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		internalError(w, "start deployment", err)
		return
	}
	slog.Info("deployment started", "id", id, "remote", r.RemoteAddr)
	writeJSON(w, p)
}

// HandleEvent records the agent's progress on the LAN.
func (s *Service) HandleEvent(w http.ResponseWriter, r *http.Request) {
	id, token, ok := agentAuth(r)
	if !ok {
		http.Error(w, ErrDenied.Error(), http.StatusForbidden)
		return
	}
	var e plan.Event
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEventBytes)).Decode(&e); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	for i, line := range e.Lines {
		if len(line) > maxLineLength {
			e.Lines[i] = line[:maxLineLength]
		}
	}
	err := s.Report(r.Context(), id, token, e)
	if errors.Is(err, ErrDenied) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		internalError(w, "record deployment progress", err)
		return
	}
	switch e.State {
	case plan.StateSucceeded:
		slog.Info("deployment succeeded", "id", id)
	case plan.StateFailed:
		slog.Warn("deployment failed", "id", id, "err", e.Error)
	}
	w.WriteHeader(http.StatusNoContent)
}

func agentAuth(r *http.Request) (id int64, token string, ok bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, "", false
	}
	token, ok = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return id, token, ok
}

func internalError(w http.ResponseWriter, action string, err error) {
	slog.Error(action, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write json", "err", err)
	}
}
