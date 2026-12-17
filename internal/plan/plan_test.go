package plan

import (
	"strings"
	"testing"
	"time"
)

func TestMergePatchAndDiff(t *testing.T) {
	old := map[string]any{"size": "10Gi", "users": map[string]any{"a": map[string]any{}, "b": map[string]any{}}}
	n := MergePatch(old, map[string]any{"size": "20Gi", "users": map[string]any{"b": nil, "c": map[string]any{}}})
	if _, ok := n["users"].(map[string]any)["b"]; ok {
		t.Fatal("null must delete")
	}
	if old["size"] != "10Gi" {
		t.Fatal("input must not be mutated")
	}
	d := strings.Join(Diff(old, n), "\n")
	for _, want := range []string{`size: "10Gi" -> "20Gi"`, `users.b: {} -> (none)`, `users.c: (none) -> {}`} {
		if !strings.Contains(d, want) {
			t.Fatalf("diff missing %q in:\n%s", want, d)
		}
	}
}

func TestTokens(t *testing.T) {
	tk := NewTokens(time.Minute)
	s := Subject{Op: "patch", Namespace: "tenant-x", Kind: "Postgres", Name: "db", ResourceVersion: "42", Payload: map[string]any{"size": "20Gi"}}
	tok := tk.Issue(s)
	if err := tk.Verify(tok, s); err != nil {
		t.Fatal(err)
	}
	s2 := s
	s2.ResourceVersion = "43"
	if tk.Verify(tok, s2) == nil {
		t.Fatal("changed object must invalidate the token")
	}
	s3 := s
	s3.Payload = map[string]any{"size": "30Gi"}
	if tk.Verify(tok, s3) == nil {
		t.Fatal("different patch must invalidate the token")
	}
	s4 := s
	s4.Caller = "someone-else"
	if tk.Verify(tok, s4) == nil {
		t.Fatal("a token planned by one caller must not work for another")
	}
	tk.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if tk.Verify(tok, s) == nil {
		t.Fatal("expired token must fail")
	}
}

func TestDiffIgnoresNumericTypes(t *testing.T) {
	old := map[string]any{"replicas": int64(2), "quorum": map[string]any{"min": int64(0)}}
	n := MergePatch(old, map[string]any{"size": "5Gi"})
	d := Diff(old, n)
	if len(d) != 1 || d[0] != `size: (none) -> "5Gi"` {
		t.Fatalf("want only the size change, got %v", d)
	}
}
