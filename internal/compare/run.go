// Package compare says what changed between two runs of a program (S20): how much
// energy, and in which part of it. It works on answers of /api/v1 only, so it never
// needs root. Every number is an estimate, like the ones it compares.
package compare

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// RunVersion is the version of the run file's layout.
const RunVersion = 1

// Run is a saved run: what the agent answered for one window.
type Run struct {
	Version int                `json:"version"`
	Agent   api.HealthResponse `json:"agent"` // energy source, event, idle watts
	Flame   api.FlameResponse  `json:"flame"` // every stack with its joules
}

// Seconds is the time the run covers.
func (r Run) Seconds() float64 {
	return r.Flame.Window.To.Sub(r.Flame.Window.From).Seconds()
}

// Save writes the run to a file.
func (r Run) Save(path string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// Load reads a file written by Save.
func Load(path string) (Run, error) {
	var r Run
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s is not a file from 'ecobpf record': %w", path, err)
	}
	if r.Version != RunVersion {
		return r, fmt.Errorf("%s is not a file from 'ecobpf record' of this version", path)
	}
	if r.Seconds() <= 0 {
		return r, fmt.Errorf("%s holds no intervals", path)
	}
	return r, nil
}
