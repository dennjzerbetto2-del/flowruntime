package expr

import "testing"

func TestResolvePreservesTypesAndInterpolates(t *testing.T) {
	ctx := Context{Request: Request{Path: map[string]any{"id": "42"}, Body: map[string]any{"count": 3}}, Steps: map[string]StepResult{"customer": {Status: 200, Body: map[string]any{"id": 7}}}}
	got, err := Resolve(map[string]any{"id": "${request.path.id}", "count": "${request.body.count}", "label": "customer-${steps.customer.body.id}"}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if m["id"] != "42" {
		t.Fatalf("id: %#v", m["id"])
	}
	if m["count"] != 3 {
		t.Fatalf("count type/value: %#v", m["count"])
	}
	if m["label"] != "customer-7" {
		t.Fatalf("label: %#v", m["label"])
	}
}
func TestResolveUnknownStepFails(t *testing.T) {
	_, err := Resolve("${steps.missing.body.id}", Context{Steps: map[string]StepResult{}})
	if err == nil {
		t.Fatal("expected unresolved reference error")
	}
}

func TestResolveStepSkippedProperty(t *testing.T) {
	got, err := Resolve("${steps.optional.skipped}", Context{Steps: map[string]StepResult{
		"optional": {Skipped: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got != true {
		t.Fatalf("skipped property = %#v, want true", got)
	}
}
