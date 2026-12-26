package upstream

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Port of the profile mode of 9router open-sse/shared/awsCredentials.js: a
// Bedrock connection may name a local AWS profile instead of carrying keys.
// Static keys are read from ~/.aws; everything else (SSO, assumed roles,
// credential_process) is resolved by the AWS CLI, which `aws sso login` needs
// anyway.

const (
	awsResolveTimeout = 15 * time.Second
	awsNoExpiryTTL    = time.Minute     // a revoked profile stops working soon
	awsRefreshLead    = 5 * time.Minute // a long stream must not outlive its key
)

// awsProfilePattern keeps the name from being read as a flag or a path.
var awsProfilePattern = regexp.MustCompile(`^[\w@+.%:][\w@+.%: -]{0,63}$`)

type awsProfileEntry struct {
	creds awsCredentials
	until time.Time
}

var awsProfiles = struct {
	sync.Mutex
	m map[string]awsProfileEntry
}{m: map[string]awsProfileEntry{}}

// awsExport is swapped in tests.
var awsExport = func(ctx context.Context, profile string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "aws", "configure", "export-credentials", "--profile="+profile, "--format=process").Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

// awsProfileCredentials resolves the keys of a local AWS profile.
func awsProfileCredentials(ctx context.Context, profile string, now time.Time) (awsCredentials, error) {
	if !awsProfilePattern.MatchString(profile) {
		return awsCredentials{}, configErr("invalid AWS profile name %q", profile)
	}
	awsProfiles.Lock()
	defer awsProfiles.Unlock() // one resolution at a time
	if e, ok := awsProfiles.m[profile]; ok && e.until.After(now) {
		return e.creds, nil
	}
	if c, ok := awsStaticProfile(profile); ok {
		awsProfiles.m[profile] = awsProfileEntry{c, now.Add(awsNoExpiryTTL)}
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, awsResolveTimeout)
	defer cancel()
	out, err := awsExport(ctx, profile)
	var got struct {
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string
		SessionToken    string
		Expiration      time.Time
	}
	if err == nil {
		err = json.Unmarshal(out, &got)
	}
	if err == nil && (got.AccessKeyID == "" || got.SecretAccessKey == "") {
		err = fmt.Errorf("the profile has no usable credentials")
	}
	if err != nil {
		return awsCredentials{}, configErr("Could not resolve AWS credentials for profile %q: %v. If this profile uses IAM Identity Center, run: aws sso login --profile %s", profile, err, profile)
	}
	c := awsCredentials{AccessKeyID: got.AccessKeyID, SecretAccessKey: got.SecretAccessKey, SessionToken: got.SessionToken}
	until := now.Add(awsNoExpiryTTL)
	if !got.Expiration.IsZero() {
		until = got.Expiration.Add(-awsRefreshLead)
	}
	awsProfiles.m[profile] = awsProfileEntry{c, until}
	return c, nil
}

// awsStaticProfile reads keys written directly in ~/.aws/credentials or config.
func awsStaticProfile(profile string) (awsCredentials, bool) {
	home, _ := os.UserHomeDir()
	for _, f := range []struct{ env, name string }{{"AWS_SHARED_CREDENTIALS_FILE", "credentials"}, {"AWS_CONFIG_FILE", "config"}} {
		path := os.Getenv(f.env)
		if path == "" {
			path = filepath.Join(home, ".aws", f.name)
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		kv, in := map[string]string{}, false
		for sc := bufio.NewScanner(file); sc.Scan(); {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "[") {
				name := strings.TrimSpace(strings.Trim(line, "[]"))
				in = strings.TrimSpace(strings.TrimPrefix(name, "profile ")) == profile
			} else if k, v, ok := strings.Cut(line, "="); ok && in && !strings.HasPrefix(line, "#") {
				kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		file.Close()
		if kv["aws_access_key_id"] != "" && kv["aws_secret_access_key"] != "" {
			return awsCredentials{AccessKeyID: kv["aws_access_key_id"], SecretAccessKey: kv["aws_secret_access_key"], SessionToken: kv["aws_session_token"]}, true
		}
	}
	return awsCredentials{}, false
}
