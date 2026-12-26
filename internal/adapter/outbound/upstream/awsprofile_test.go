package upstream

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAWSProfileCredentials(t *testing.T) {
	dir := t.TempDir()
	cred := filepath.Join(dir, "credentials")
	if err := os.WriteFile(cred, []byte("[other]\naws_access_key_id=X\n[st-test]\naws_access_key_id = AK\naws_secret_access_key = a=b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", cred)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "none"))
	calls := 0
	old := awsExport
	defer func() { awsExport = old }()
	awsExport = func(context.Context, string) ([]byte, error) {
		calls++
		return []byte(`{"Version":1,"AccessKeyId":"SSO","SecretAccessKey":"s","SessionToken":"t","Expiration":"2030-01-01T01:00:00Z"}`), nil
	}
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if c, err := awsProfileCredentials(context.Background(), "st-test", now); err != nil || c.AccessKeyID != "AK" || c.SecretAccessKey != "a=b" || calls != 0 {
		t.Fatalf("static: %v %v calls=%d", c, err, calls)
	}
	for _, at := range []time.Duration{0, 50 * time.Minute, 56 * time.Minute} { // the last is inside the refresh lead
		if c, err := awsProfileCredentials(context.Background(), "sso-test", now.Add(at)); err != nil || c.SessionToken != "t" {
			t.Fatalf("sso: %v %v", c, err)
		}
	}
	if calls != 2 {
		t.Errorf("resolved %d times, want 2", calls)
	}
	if _, err := awsProfileCredentials(context.Background(), "--endpoint-url=x", now); err == nil {
		t.Error("a flag was accepted as a profile name")
	}
}
