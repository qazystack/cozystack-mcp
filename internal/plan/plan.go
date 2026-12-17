// Package plan computes what a write would change WITHOUT asking the server (no server-side dry-run: the Cozystack v1.6
// aggregated API applied "dry-run" writes) and issues short-lived confirmation tokens bound to exactly that change.
package plan

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// MergePatch applies an RFC 7386 JSON merge patch to a copy of doc.
func MergePatch(doc, patch map[string]any) map[string]any {
	out := deepCopy(doc)
	if out == nil {
		out = map[string]any{}
	}
	for k, pv := range patch {
		if pv == nil {
			delete(out, k)
			continue
		}
		if pm, ok := pv.(map[string]any); ok {
			dm, _ := out[k].(map[string]any)
			out[k] = MergePatch(dm, pm)
			continue
		}
		out[k] = deepCopy1(pv)
	}
	return out
}

// Diff lists changed leaf paths as "path: old -> new" (sorted). Both sides are normalised through JSON first, so an
// int64 from the API and a float64 from a JSON patch compare equal.
func Diff(oldM, newM map[string]any) []string {
	oldM, newM = deepCopy(oldM), deepCopy(newM)
	var out []string
	var walk func(o, n any, path string)
	walk = func(o, n any, path string) {
		om, ook := o.(map[string]any)
		nm, nok := n.(map[string]any)
		if ook && nok {
			keys := map[string]bool{}
			for k := range om {
				keys[k] = true
			}
			for k := range nm {
				keys[k] = true
			}
			for k := range keys {
				p := k
				if path != "" {
					p = path + "." + k
				}
				walk(om[k], nm[k], p)
			}
			return
		}
		if !reflect.DeepEqual(o, n) {
			out = append(out, fmt.Sprintf("%s: %s -> %s", path, short(o), short(n)))
		}
	}
	walk(oldM, newM, "")
	sort.Strings(out)
	return out
}

func short(v any) string {
	if v == nil {
		return "(none)"
	}
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

func deepCopy(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func deepCopy1(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// Tokens signs plans. The key lives only in this process: a restart invalidates every outstanding plan.
type Tokens struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

func NewTokens(ttl time.Duration) *Tokens {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err)
	}
	return &Tokens{key: k, ttl: ttl, now: time.Now}
}

// Subject identifies exactly one write.
type Subject struct {
	Op, Namespace, Kind, Name, ResourceVersion string
	Cluster                                    string // which cluster the plan was made for
	Caller                                     string // who planned (HTTP mode); empty in stdio mode
	Payload                                    any    // the patch or the full spec
}

func (s Subject) digest() string {
	b, _ := json.Marshal(s.Payload)
	h := sha256.Sum256(b)
	return strings.Join([]string{s.Cluster, s.Op, s.Namespace, s.Kind, s.Name, s.ResourceVersion, s.Caller, base64.RawURLEncoding.EncodeToString(h[:])}, "|")
}

func (t *Tokens) Issue(s Subject) string {
	exp := t.now().Add(t.ttl).Unix()
	msg := fmt.Sprintf("%d|%s", exp, s.digest())
	mac := hmac.New(sha256.New, t.key)
	mac.Write([]byte(msg))
	return fmt.Sprintf("%d.%s", exp, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
}

func (t *Tokens) Verify(token string, s Subject) error {
	var exp int64
	var sig string
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return fmt.Errorf("malformed confirmation token")
	}
	if _, err := fmt.Sscanf(parts[0], "%d", &exp); err != nil {
		return fmt.Errorf("malformed confirmation token")
	}
	sig = parts[1]
	if t.now().Unix() > exp {
		return fmt.Errorf("confirmation token expired: plan again")
	}
	mac := hmac.New(sha256.New, t.key)
	_, _ = fmt.Fprintf(mac, "%d|%s", exp, s.digest())
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return fmt.Errorf("confirmation token does not match this change (different patch, object changed since the plan, or another server): plan again")
	}
	return nil
}

// Normalize returns a JSON-normalised copy (numbers become float64), so API objects and JSON patches compare equal.
func Normalize(m map[string]any) map[string]any { return deepCopy(m) }
