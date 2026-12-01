package extra

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

type legacyJSONData struct {
	dummyData
	Items   []string          `json:"items"`
	Labels  map[string]string `json:"labels"`
	Enabled bool              `json:"enabled,omitempty"`
	Count   int               `json:"count,omitempty"`
	At      time.Time         `json:"at,omitempty"`
	Raw     json.RawMessage   `json:"raw"`
}

func TestSetExtraPreservesLegacyJSONShape(t *testing.T) {
	input := legacyJSONData{dummyData: dummyData{Foo: "<html>&"}, Raw: json.RawMessage(`{"value":1}`)}
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]any
	if err = json.Unmarshal(encoded, &expected); err != nil {
		t.Fatal(err)
	}
	var record WithExtraField
	if err = record.SetExtra("json-compatibility", input); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(record.Extra, expected) {
		t.Fatalf("extra = %#v, want %#v", record.Extra, expected)
	}
}
