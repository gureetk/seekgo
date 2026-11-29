// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"fmt"
	"slices"
	"sync"
)

// Registry holds the engines by ID. It is safe for concurrent use. The
// server registers each engine at startup; this package never imports the
// engine sub-packages.
type Registry struct {
	mu    sync.RWMutex
	byID  map[string]Engine
	order []string
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]Engine{}}
}

// Register adds e. It refuses an empty ID and an ID that is already
// registered.
func (r *Registry) Register(e Engine) error {
	id := e.Info().ID
	if id == "" {
		return fmt.Errorf("engine: register: empty ID")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[id]; ok {
		return fmt.Errorf("engine: register: %q is already registered", id)
	}
	r.byID[id] = e
	r.order = append(r.order, id)
	return nil
}

// Get returns the engine with this ID.
func (r *Registry) Get(id string) (Engine, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.byID[id]
	return e, ok
}

// IDs returns the registered IDs in the order they were registered.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// Select returns the engines named in ids that serve category c, in the
// order of ids. An ID that is unknown or listed twice is left out after
// its first use. The caller passes the config's order with the disabled
// engines removed, or the engines a request names.
func (r *Registry) Select(c Category, ids []string) []Engine {
	if c == "" {
		c = Web
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]bool{}
	var out []Engine
	for _, id := range ids {
		e, ok := r.byID[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		if slices.Contains(e.Info().Categories, c) {
			out = append(out, e)
		}
	}
	return out
}
