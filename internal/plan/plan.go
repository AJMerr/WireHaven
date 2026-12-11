// Package plan defines what the server asks an agent in the live environment to install,
// and the progress the agent reports back.
package plan

const (
	OSArch = "arch"

	ModeFresh = "fresh"
)

type Plan struct {
	DeploymentID int64  `json:"deployment_id"`
	OS           string `json:"os"`
	Mode         string `json:"mode"`
	Hostname     string `json:"hostname"`
	Disk         Disk   `json:"disk"`
	Timezone     string `json:"timezone"`
	Locale       string `json:"locale"`
	Keymap       string `json:"keymap"`
	Users        []User `json:"users"`

	// Mirrors are pacman Server lines, tried in order.
	Mirrors []string `json:"mirrors"`

	Kernel   string   `json:"kernel"`
	Packages []string `json:"packages"`
	Services []string `json:"services"`
	Files    []File   `json:"files"`
}

type Disk struct {
	Name      string `json:"name"`
	Serial    string `json:"serial,omitempty"`
	SizeBytes uint64 `json:"size_bytes"`
}

type User struct {
	Name         string `json:"name"`
	PasswordHash string `json:"password_hash"`
	Admin        bool   `json:"admin"`
}

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    uint32 `json:"mode"`
}

const (
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
)

// Event is a progress report from the agent. Any combination of fields may be set.
type Event struct {
	Step  string   `json:"step,omitempty"`
	Lines []string `json:"lines,omitempty"`
	State string   `json:"state,omitempty"`
	Error string   `json:"error,omitempty"`
}
