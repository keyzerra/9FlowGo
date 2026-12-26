package http

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// The edit form sends back what it was shown: masked values and a blank session
// token must not replace the saved ones.
func TestEditKeepsSavedSecrets(t *testing.T) {
	p := catalog.Provider{ID: "bedrock", Options: []string{"region", "accessKeyId", "sessionToken", "profile"}}
	saved := map[string]string{"region": "us-east-1", "accessKeyId": "AKIAEXAMPLE1234", "sessionToken": "session-token-value"}
	shown := compatConnection(&connection.Connection{Provider: "bedrock", Options: saved}, providerIDs{})["providerSpecificData"].(map[string]any)
	if shown["accessKeyId"] != "AKIAEXAMPLE1234" {
		t.Errorf("access key id shown as %v", shown["accessKeyId"])
	}
	if _, ok := shown["sessionToken"]; ok {
		t.Error("the session token left the server")
	}
	edit := func(v map[string]any) map[string]string {
		out, err := connectionOptions(p, saved, v, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	o := edit(map[string]any{"region": "eu-west-1", "accessKeyId": connection.Mask(saved["accessKeyId"]), "sessionToken": "", "profile": ""})
	if o["region"] != "eu-west-1" || o["accessKeyId"] != saved["accessKeyId"] || o["sessionToken"] != saved["sessionToken"] {
		t.Errorf("after an edit: %v", o)
	}
	if o = edit(map[string]any{"sessionToken": nil, "accessKeyId": "AKIANEW"}); o["sessionToken"] != "" || o["accessKeyId"] != "AKIANEW" {
		t.Errorf("clearing the token: %v", o)
	}
}
