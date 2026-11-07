package facade4spaceus

import (
	"encoding/json/v2"
	"strings"
	"testing"
)

func TestAddSpaceMetricRequest_Decoding(t *testing.T) {
	var request AddSpaceMetricRequest
	if err := json.UnmarshalRead(strings.NewReader(`{"metric":{"title": "Test metric"}}`), &request); err != nil {
		t.Fatal(err)
	}
	if request.Metric.Title != "Test metric" {
		t.Errorf("Title expected to be [Test metric], got: %s", request.Metric.Title)
	}
}
