package upstream

import (
	"encoding/json"
	"testing"
)

func TestNousFreeModel(t *testing.T) {
	var list any
	_ = json.Unmarshal([]byte(`{"data":[{"id":"a/paid"},{"id":"b/pic:free","architecture":{"output_modalities":["image"]}},{"id":"c/text:free","architecture":{"output_modalities":["text"]}}]}`), &list)
	if m := nousFreeModel(list); m != "c/text:free" {
		t.Error(m)
	}
	if m := nousFreeModel(nil); m != NousValidationModel {
		t.Error(m)
	}
}
