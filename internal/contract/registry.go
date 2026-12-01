package contract

import (
	"slices"
	"sync"
)

// Registry stores declarative operation contracts keyed by operation name.
type Registry struct {
	mu  sync.RWMutex
	ops map[string]OperationSpec
}

// NewRegistry creates an empty operation Registry.
func NewRegistry() *Registry {
	return &Registry{
		ops: make(map[string]OperationSpec),
	}
}

// Register adds or replaces an OperationSpec in the registry.
func (r *Registry) Register(spec OperationSpec) {
	if spec.Name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ops == nil {
		r.ops = make(map[string]OperationSpec)
	}
	r.ops[spec.Name] = spec
}

// Get looks up an OperationSpec by name.
func (r *Registry) Get(name string) (OperationSpec, bool) {
	if r == nil {
		return OperationSpec{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.ops[name]
	return spec, ok
}

// Count returns the number of registered operations.
func (r *Registry) Count() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.ops)
}

// List returns sorted OperationInfo DTOs enriched with script digests from scripts.
func (r *Registry) List(scripts ScriptProvider) []OperationInfo {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	names := make([]string, 0, len(r.ops))
	for name := range r.ops {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]OperationInfo, 0, len(names))
	for _, name := range names {
		spec := r.ops[name]
		var digest string
		if scripts != nil {
			digest, _ = scripts.Digest(spec.ScriptID)
		}
		var params []ParamSpec
		if len(spec.Params) > 0 {
			params = make([]ParamSpec, len(spec.Params))
			copy(params, spec.Params)
		}
		out = append(out, OperationInfo{
			Name:         spec.Name,
			ScriptID:     spec.ScriptID,
			ScriptDigest: digest,
			Rendered:     spec.Rendered,
			Description:  spec.Description,
			Params:       params,
		})
	}
	r.mu.RUnlock()
	return out
}

// DefaultRegistry returns a Registry populated with all standard LinkedIn operations.
func DefaultRegistry() *Registry {
	reg := NewRegistry()
	registerLinkedInOps(reg)
	return reg
}
