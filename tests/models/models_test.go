package models_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"opencode-ai-free-proxy-golang/internal/models"
)

// TestFilterFreeModelsKeepsOnlyFreeEntries verifies the happy path: only
// entries whose id ends in "-free" survive, all other top-level keys are
// preserved, and the retained entries keep their own fields. Assertions are
// semantic (unmarshal + DeepEqual), never byte-level.
func TestFilterFreeModelsKeepsOnlyFreeEntries(t *testing.T) {
	input := []byte(`{"object":"list","created":123,"data":[` +
		`{"id":"deepseek-v4-flash-free","object":"model"},` +
		`{"id":"claude-3-5-sonnet","object":"model"},` +
		`{"id":"mimo-v2.5-free","object":"model"}]}`)

	got := models.FilterFreeModels(input)

	var parsed map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, got)
	}
	want := map[string]any{
		"object":  "list",
		"created": float64(123),
		"data": []any{
			map[string]any{"id": "deepseek-v4-flash-free", "object": "model"},
			map[string]any{"id": "mimo-v2.5-free", "object": "model"},
		},
	}
	if !reflect.DeepEqual(parsed, want) {
		t.Errorf("filtered output mismatch:\n got: %#v\nwant: %#v", parsed, want)
	}
}

// TestFilterFreeModelsInvalidJSONPassthrough verifies invalid JSON is
// returned byte-identical to the input.
func TestFilterFreeModelsInvalidJSONPassthrough(t *testing.T) {
	input := []byte("{bad json")
	got := models.FilterFreeModels(input)
	if !bytes.Equal(got, input) {
		t.Errorf("invalid JSON must pass through byte-identical:\n got: %q\nwant: %q", got, input)
	}
}

// TestFilterFreeModelsNonArrayDataPassthrough verifies a top-level "data"
// that is missing or not an array is returned byte-identical to the input.
func TestFilterFreeModelsNonArrayDataPassthrough(t *testing.T) {
	for name, input := range map[string][]byte{
		"data-object":  []byte(`{"data":{"id":"x-free"}}`),
		"data-missing": []byte(`{"object":"list"}`),
		"data-null":    []byte(`{"data":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			got := models.FilterFreeModels(input)
			if !bytes.Equal(got, input) {
				t.Errorf("non-array data must pass through byte-identical:\n got: %q\nwant: %q", got, input)
			}
		})
	}
}

// TestFilterFreeModelsNonStringIDDropped verifies entries whose id is not a
// string (number, null, array) are dropped while valid string-id entries are
// kept. Assertions are semantic.
func TestFilterFreeModelsNonStringIDDropped(t *testing.T) {
	input := []byte(`{"data":[` +
		`{"id":"ok-free"},` +
		`{"id":123},` +
		`{"id":null},` +
		`{"id":["x-free"]}]}`)

	got := models.FilterFreeModels(input)

	var parsed map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, got)
	}
	data, ok := parsed["data"].([]any)
	if !ok {
		t.Fatalf("data field is not an array: %#v", parsed["data"])
	}
	var ids []string
	for _, el := range data {
		m, ok := el.(map[string]any)
		if !ok {
			t.Fatalf("data element is not an object: %#v", el)
		}
		id, ok := m["id"].(string)
		if !ok {
			t.Fatalf("data element id is not a string: %#v", m["id"])
		}
		ids = append(ids, id)
	}
	want := []string{"ok-free"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("surviving ids mismatch:\n got: %#v\nwant: %#v", ids, want)
	}
}
