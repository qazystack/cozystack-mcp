package cozy

import "testing"

// A trimmed copy of the Redis ApplicationDefinition schema (Cozystack v1.6).
const redisSchema = `{"type":"object","properties":{
 "replicas":{"type":"integer","default":2},
 "size":{"default":"1Gi","pattern":"^(\\+|-)?(([0-9]+(\\.[0-9]*)?)|(\\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\\+|-)?(([0-9]+(\\.[0-9]*)?)|(\\.[0-9]+))))?$","anyOf":[{"type":"integer"},{"type":"string"}],"x-kubernetes-int-or-string":true},
 "storageClass":{"type":"string","default":""},
 "resourcesPreset":{"type":"string","default":"t1.nano","enum":["t1.nano","t1.micro","t1.small"]},
 "external":{"type":"boolean","default":false}}}`

func TestValidateSpec(t *testing.T) {
	if p, err := ValidateSpec([]byte(redisSchema), map[string]any{"replicas": 1, "size": "2Gi"}); err != nil || len(p) != 0 {
		t.Fatalf("valid spec rejected: %v %v", p, err)
	}
	if p, _ := ValidateSpec([]byte(redisSchema), map[string]any{"replicas": "two"}); len(p) == 0 {
		t.Fatal("wrong type accepted")
	}
	if p, _ := ValidateSpec([]byte(redisSchema), map[string]any{"resourcesPreset": "huge"}); len(p) == 0 {
		t.Fatal("value outside enum accepted")
	}
	if p, _ := ValidateSpec([]byte(redisSchema), map[string]any{"size": "lots"}); len(p) == 0 {
		t.Fatal("bad quantity accepted")
	}
}

// Trimmed from the Postgres ApplicationDefinition (Cozystack v1.6): an object default {} whose own required fields have
// defaults, and a map whose values have defaulted fields.
const postgresSchema = `{"type":"object","properties":{
 "bootstrap":{"type":"object","default":{},"required":["enabled","oldName"],"properties":{
   "enabled":{"type":"boolean","default":false},"oldName":{"type":"string","default":""}}},
 "users":{"type":"object","default":{},"additionalProperties":{"type":"object","required":["replication"],
   "properties":{"replication":{"type":"boolean","default":false}}}}}}`

func TestValidateSpecNestedDefaults(t *testing.T) {
	if p, err := ValidateSpec([]byte(postgresSchema), map[string]any{}); err != nil || len(p) != 0 {
		t.Fatalf("minimal spec rejected (nested defaults not applied): %v %v", p, err)
	}
	if p, err := ValidateSpec([]byte(postgresSchema), map[string]any{"users": map[string]any{"app": map[string]any{}}}); err != nil || len(p) != 0 {
		t.Fatalf("map value defaults not applied: %v %v", p, err)
	}
	if p, _ := ValidateSpec([]byte(postgresSchema), map[string]any{"bootstrap": map[string]any{"enabled": "yes"}}); len(p) == 0 {
		t.Fatal("wrong nested type accepted")
	}
}
