// Package economy holds the presets of proposal 0011's Models and tiers panel (console-api.md, "Economy presets"):
// Defaults and Economy, an embedded, dated data file so a release changes their values without code.
package economy

import (
	_ "embed" // the presets are embedded
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/bkuberek/codeatc/internal/store"
)

//go:embed presets.json
var embedded []byte

// ProjectKeys are the project's settings outside projects.economy that a preset may set, each with its bounds.
var ProjectKeys = map[string][2]int{"stop_idle_workers_after_minutes": {0, 10080}}

// NotPreset are the economy settings a preset leaves alone: no preset turns the budget guard on, and preset names the
// preset applied.
var NotPreset = []string{"budget_guard", "preset"}

// Preset is one preset: its name, the button's label, its economy settings and the project's other settings it sets.
type Preset struct {
	Name    string                     `json:"name"`
	Label   string                     `json:"label"`
	Economy map[string]json.RawMessage `json:"economy"`
	Project map[string]int             `json:"project"`
}

// File is the presets file.
type File struct {
	AsOf    string   `json:"as_of"`
	Source  string   `json:"source"`
	Notes   []string `json:"notes"`
	Presets []Preset `json:"presets"`
}

// Parse reads a presets file and checks it: a date, the presets defaults and economy, and in each every economy
// setting but NotPreset with a value PATCH accepts (null is the setting's default), and only ProjectKeys in range.
func Parse(raw []byte) (*File, error) {
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("economy: the presets file is not JSON: %w", err)
	}
	if f.AsOf == "" {
		return nil, errors.New("economy: the presets file has no as_of date")
	}
	var names []string
	for _, p := range f.Presets {
		names = append(names, p.Name)
		if err := checkPreset(p); err != nil {
			return nil, fmt.Errorf("economy: preset %s: %w", p.Name, err)
		}
	}
	if !slices.Equal(names, []string{store.PresetDefaults, store.PresetEconomy}) {
		return nil, fmt.Errorf("economy: the presets are %v, want defaults and economy", names)
	}
	return &f, nil
}

func checkPreset(p Preset) error {
	if p.Label == "" {
		return errors.New("no label")
	}
	for _, k := range store.EconomyKeys() {
		_, has := p.Economy[k]
		switch {
		case slices.Contains(NotPreset, k) && has:
			return fmt.Errorf("sets %s, which no preset sets", k)
		case !slices.Contains(NotPreset, k) && !has:
			return fmt.Errorf("leaves out the economy setting %s", k)
		}
	}
	// MergeEconomy refuses an unknown key and a value out of range, and drops a null, the setting's default.
	patch, err := json.Marshal(p.Economy)
	if err != nil {
		return err
	}
	if _, err := store.MergeEconomy(nil, patch); err != nil {
		return err
	}
	for k, v := range p.Project {
		bounds, ok := ProjectKeys[k]
		if !ok {
			return fmt.Errorf("sets the unknown project setting %s", k)
		}
		if v < bounds[0] || v > bounds[1] {
			return fmt.Errorf("%s is %d, out of %d to %d", k, v, bounds[0], bounds[1])
		}
	}
	return nil
}

// EconomyPatch is the preset's economy settings as a merge patch, with preset naming it: what applying it sends.
func (p Preset) EconomyPatch() json.RawMessage {
	doc := make(map[string]json.RawMessage, len(p.Economy)+1)
	for k, v := range p.Economy {
		doc[k] = v
	}
	doc["preset"], _ = json.Marshal(p.Name)
	out, _ := json.Marshal(doc)
	return out
}

// Find is the preset of the name, false for none.
func (f *File) Find(name string) (Preset, bool) {
	for _, p := range f.Presets {
		if p.Name == name {
			return p, true
		}
	}
	return Preset{}, false
}

var (
	once   sync.Once
	loaded *File
	errBad error
)

// Default is the embedded presets file. A file that does not parse is a build error, which the package's test catches.
func Default() (*File, error) {
	once.Do(func() { loaded, errBad = Parse(embedded) })
	return loaded, errBad
}
