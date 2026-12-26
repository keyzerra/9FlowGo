package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/config/kiroClient.js, open-sse/shared/kiroIdentity.js
// and the endpoint half of kiroConstants.js.
//
// SECURITY: these headers impersonate the Kiro IDE. Kiro's client-version gate
// rejects anything older, and the original warns that using the service
// outside the IDE may cost the account.

const (
	// kiroIDEVersion is the current stable IDE release; the gate's floor rises
	// to 0.12.291 on 2027-01-15.
	kiroIDEVersion   = "1.4.154"
	kiroSDKVersion   = "1.0.0"
	kiroAgentOS      = "windows"
	kiroAgentOSVer   = "10.0.26200"
	kiroNodeVersion  = "22.21.1"
	kiroACPUserAgent = "KiroIDE-1.4.154-KiroIDE/acp-client"

	kiroTarget = "AmazonCodeWhispererStreamingService.GenerateAssistantResponse"
)

// kiroSDKClients: the IDE uses one AWS SDK client per API and names it in the
// User-Agent — streaming for generateAssistantResponse, runtime for the rest.
var kiroSDKClients = map[string]struct{ api, metrics string }{
	"streaming": {"codewhispererstreaming", "E"},
	"runtime":   {"codewhispererruntime", "N,E"},
}

// kiroServiceRegions bounds which region may be spliced into the hostname that
// receives the bearer token.
var kiroServiceRegions = map[string]map[string]bool{
	"q":             {"us-east-1": true, "eu-central-1": true},
	"runtime":       {"us-east-1": true, "eu-central-1": true},
	"codewhisperer": {"us-east-1": true},
}

var (
	kiroRegionRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	kiroServiceRe = regexp.MustCompile(`//([a-z]+)\.[a-z0-9-]+\.amazonaws\.com`)
	kiroHostRe    = regexp.MustCompile(`([a-z]+)\.[a-z0-9-]+\.amazonaws\.com`)
)

// kiroEndpointFallback are the statuses that mean "try the next surface".
var kiroEndpointFallback = map[int]bool{401: true, 403: true, 404: true}

// kiroAuthMethod reads the sign-in method the account was created with.
func kiroAuthMethod(call port.UpstreamCall) string { return psdString(call, "authMethod") }

// kiroIdentityHeaders is buildKiroIdentityHeaders. The machine id is a sha256
// of the account's most stable identifier, so a rotating access token keeps
// the same id and no raw credential reaches the header.
func kiroIdentityHeaders(call port.UpstreamCall, client string) map[string]string {
	seed := firstNonEmpty(psdString(call, "clientId"), psdString(call, "profileArn"), call.APIKey, call.Secret, "kiro-anonymous")
	sum := sha256.Sum256([]byte(seed))
	identity := "KiroIDE-" + kiroIDEVersion + "-" + hex.EncodeToString(sum[:])
	sdk, ok := kiroSDKClients[client]
	if !ok {
		sdk = kiroSDKClients["runtime"]
	}
	return map[string]string{
		"User-Agent": "aws-sdk-js/" + kiroSDKVersion + " ua/2.1 os/" + kiroAgentOS + "#" + kiroAgentOSVer +
			" lang/js md/nodejs#" + kiroNodeVersion + " api/" + sdk.api + "#" + kiroSDKVersion +
			" m/" + sdk.metrics + " " + identity,
		"x-amz-user-agent": "aws-sdk-js/" + kiroSDKVersion + " " + identity,
	}
}

// kiroRegion is the account's region, or us-east-1.
func kiroRegion(call port.UpstreamCall) string {
	region := strings.TrimSpace(psdString(call, "region"))
	if region == "" {
		return "us-east-1"
	}
	return region
}

// kiroEndpoints orders the surfaces for this sign-in.
//
// Kiro deprecated the legacy path-style generateAssistantResponse on
// runtime.*.kiro.dev, which now answers valid modern payloads with 400
// REQUEST_BODY_INVALID — and a 400 is terminal — so kiro.dev is never first.
// The Amazon surfaces answer a foreign token with 401/403, which does fall
// through, so trying them first is safe for every method.
func kiroEndpoints(call port.UpstreamCall) []string {
	region := kiroRegion(call)
	regionalize := func(u string) string {
		if !strings.Contains(u, "amazonaws.com") {
			return u
		}
		m := kiroServiceRe.FindStringSubmatch(u)
		if m == nil || !kiroRegionRe.MatchString(region) || !kiroServiceRegions[m[1]][region] {
			return u
		}
		return kiroHostRe.ReplaceAllString(u, "$1."+region+".amazonaws.com")
	}
	base := builtin.KiroBaseURLs
	if call.Provider.BaseURL != "" && call.Provider.BaseURL != base[0] {
		// An operator override replaces the first surface only.
		base = append([]string{call.Provider.BaseURL}, base[1:]...)
	}
	var q, amazon, others []string
	for _, u := range base {
		if !strings.Contains(u, "amazonaws.com") {
			others = append(others, u)
			continue
		}
		u = regionalize(u)
		if strings.Contains(u, "://q.") {
			q = append(q, u)
		} else {
			amazon = append(amazon, u)
		}
	}
	out := append(append(q, amazon...), others...)
	if len(out) == 0 {
		return base
	}
	return out
}

// kiroRequestHeaders is buildHeaders: the IDE identity plus the auth the
// sign-in method needs.
func kiroRequestHeaders(req *http.Request, call port.UpstreamCall) {
	for k, v := range call.Provider.Headers {
		req.Header.Set(k, v)
	}
	for k, v := range kiroIdentityHeaders(call, "streaming") {
		req.Header.Set(k, v)
	}
	req.Header.Set("Amz-Sdk-Request", "attempt=1; max=3")
	req.Header.Set("Amz-Sdk-Invocation-Id", copilotRequestID())
	if strings.Contains(req.URL.String(), "://codewhisperer.") {
		req.Header.Set("X-Amz-Target", kiroTarget)
	}

	// An API key is stored as the secret and sent as a bearer token like an
	// OAuth one, with TokenType so CodeWhisperer treats it as a long-lived
	// key. An enterprise (external_idp) token needs EXTERNAL_IDP to bind to
	// its profile.
	method := kiroAuthMethod(call)
	apiKey := call.APIKey
	if method == "api_key" && apiKey == "" {
		apiKey = call.Secret
	}
	switch {
	case method == "api_key" && apiKey != "":
		req.Header.Set("Authorization", "Bearer "+apiKey)
		req.Header.Set("TokenType", "API_KEY")
	case call.Secret != "":
		req.Header.Set("Authorization", "Bearer "+call.Secret)
		if method == "external_idp" {
			req.Header.Set("TokenType", "EXTERNAL_IDP")
		}
	}
	if call.Secret != "" {
		req.Header.Set("x-amz-sso-bearer", call.Secret)
	}
	req.Header.Set("x-amzn-kiro-agent-mode", "spec")
	req.Header.Set("x-amzn-codewhisperer-machine-id", "kiro-desktop")
	if arn := psdString(call, "profileArn"); arn != "" {
		req.Header.Set("x-amzn-codewhisperer-profile-arn", arn)
	}
}

// KiroDefaultProfileARNs are the public CodeWhisperer profiles an account
// falls back to. Builder ID and social sign-ins map to different ones.
var KiroDefaultProfileARNs = map[string]string{
	"builder-id": "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX",
	"social":     "arn:aws:codewhisperer:us-east-1:699475941385:profile/EHGA3GRVQMUK",
}

// kiroDefaultProfileARN is resolveDefaultProfileArn.
func kiroDefaultProfileARN(authMethod string) string {
	if authMethod == "google" || authMethod == "github" {
		return KiroDefaultProfileARNs["social"]
	}
	return KiroDefaultProfileARNs["builder-id"]
}

// kiroProfileARN picks the profile to send. api_key / idc / external_idp carry
// an account-bound profile: the shared default belongs to another account and
// would answer 403 "bearer token invalid", so they send theirs or nothing.
func kiroProfileARN(call port.UpstreamCall) string {
	arn := psdString(call, "profileArn")
	switch kiroAuthMethod(call) {
	case "api_key", "idc", "external_idp":
		return arn
	}
	if arn != "" {
		return arn
	}
	return kiroDefaultProfileARN(kiroAuthMethod(call))
}
