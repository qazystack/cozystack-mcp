package cozy

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// ValidateSpec checks a spec against an ApplicationDefinition's openAPISchema after applying its defaults (the API server
// fills defaults too, so a minimal spec must not fail on "required"). Kubernetes extensions (x-kubernetes-*,
// x-cozystack-*) are ignored. It returns human-readable problems; an empty result means valid.
func ValidateSpec(schemaJSON []byte, spec map[string]any) ([]string, error) {
	if len(schemaJSON) == 0 {
		return nil, nil
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(schemaJSON, &s); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	inst := map[string]any{}
	b, _ := json.Marshal(spec)
	_ = json.Unmarshal(b, &inst)
	applyDefaults(&s, inst)
	if err := rs.Validate(inst); err != nil {
		var out []string
		for _, line := range strings.Split(err.Error(), "\n") {
			if l := strings.TrimSpace(line); l != "" {
				out = append(out, l)
			}
		}
		return out, nil
	}
	return nil, nil
}

// applyDefaults fills defaults the way the Kubernetes API server does (structural defaulting): recursively, including inside
// a default that was just filled in and inside additionalProperties maps. jsonschema-go's ApplyDefaults stops at the first
// level, so e.g. Postgres "bootstrap": default {} failed on its required "enabled"/"oldName", which have defaults themselves.
func applyDefaults(s *jsonschema.Schema, v any) {
	obj, ok := v.(map[string]any)
	if !ok || s == nil {
		return
	}
	for name, ps := range s.Properties {
		if _, set := obj[name]; !set && len(ps.Default) > 0 {
			var d any
			if json.Unmarshal(ps.Default, &d) == nil {
				obj[name] = d
			}
		}
		if pv, set := obj[name]; set {
			applyDefaults(ps, pv)
		}
	}
	if s.AdditionalProperties != nil {
		for name, pv := range obj {
			if _, declared := s.Properties[name]; !declared {
				applyDefaults(s.AdditionalProperties, pv)
			}
		}
	}
}

// ImmutableChanges returns the spec paths that the schema marks immutable (x-kubernetes-validations rule "self == oldSelf",
// which is how Cozystack publishes its "@immutable" parameters) and whose value differs between old and new. A value missing
// on either side is read as the schema default, as the API server does.
func ImmutableChanges(schemaJSON []byte, oldSpec, newSpec map[string]any) []string {
	var root map[string]any
	if len(schemaJSON) == 0 || json.Unmarshal(schemaJSON, &root) != nil {
		return nil
	}
	var out []string
	var walk func(s map[string]any, o, n any, path string)
	walk = func(s map[string]any, o, n any, path string) {
		if s == nil {
			return
		}
		if path != "" && isImmutable(s) {
			if d, ok := s["default"]; ok {
				if o == nil {
					o = d
				}
				if n == nil {
					n = d
				}
			}
			if o != nil && canon(o) != canon(n) {
				out = append(out, path)
			}
			return
		}
		om, _ := o.(map[string]any)
		nm, _ := n.(map[string]any)
		if om == nil && nm == nil {
			return
		}
		props, _ := s["properties"].(map[string]any)
		for name, ps := range props {
			psm, _ := ps.(map[string]any)
			walk(psm, om[name], nm[name], join(path, name))
		}
		if ap, _ := s["additionalProperties"].(map[string]any); ap != nil {
			for name := range om {
				if _, declared := props[name]; !declared {
					if _, still := nm[name]; still {
						walk(ap, om[name], nm[name], join(path, name))
					}
				}
			}
		}
	}
	walk(root, any(oldSpec), any(newSpec), "")
	sort.Strings(out)
	return out
}

func isImmutable(s map[string]any) bool {
	vs, _ := s["x-kubernetes-validations"].([]any)
	for _, v := range vs {
		m, _ := v.(map[string]any)
		if r, _ := m["rule"].(string); strings.ReplaceAll(r, " ", "") == "self==oldSelf" {
			return true
		}
	}
	return false
}

// UnknownFields returns the spec paths that the schema does not declare, where the schema is closed (it lists properties
// and allows neither additionalProperties nor unknown fields). The API server prunes or ignores such fields, so a write
// that carries them does something other than what its author meant (e.g. Kubernetes.nodeGroups after worker pools moved
// to the KubernetesNodes kind).
func UnknownFields(schemaJSON []byte, spec map[string]any) []string {
	var root map[string]any
	if len(schemaJSON) == 0 || json.Unmarshal(schemaJSON, &root) != nil {
		return nil
	}
	var out []string
	var walk func(s map[string]any, v any, path string)
	walk = func(s map[string]any, v any, path string) {
		if s == nil {
			return
		}
		if arr, ok := v.([]any); ok {
			items, _ := s["items"].(map[string]any)
			for _, it := range arr {
				walk(items, it, path+"[]")
			}
			return
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return
		}
		props, _ := s["properties"].(map[string]any)
		ap := s["additionalProperties"]
		apSchema, _ := ap.(map[string]any)
		open := len(props) == 0 || ap == true || apSchema != nil || s["x-kubernetes-preserve-unknown-fields"] == true ||
			s["anyOf"] != nil || s["oneOf"] != nil || s["allOf"] != nil
		for name, child := range obj {
			if ps, declared := props[name].(map[string]any); declared {
				walk(ps, child, join(path, name))
			} else if apSchema != nil {
				walk(apSchema, child, join(path, name))
			} else if !open {
				out = append(out, join(path, name))
			}
		}
	}
	walk(root, any(spec), "")
	sort.Strings(out)
	return out
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func canon(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
