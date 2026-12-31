package catalog

import "github.com/keyzerra/9FlowGo/internal/domain/catalog"

// Builtin OAuth login configuration for providers whose official client ID is
// embedded in the binary (9router src/lib/oauth/providers/*.js + registry
// `oauth:` blocks). Unlike operator-supplied oauth-providers.json, these carry
// the provider's first-party client credentials. Operator overrides win at
// integration time (WithOAuthFile later replaces Provider.OAuth).
//
// Only providers with a first-party client ID and a standard flow the generic
// oauth transport can drive are listed; custom-flow providers (qoder, glm,
// kilocode, kimchi, kiro, chatgpt, antigravity, google-ai-plan, zed, trae,
// windsurf, cursor, opendesign, gitlab-meta) keep OAuth nil until their
// per-provider transport is ported (9FlowGo/internal/adapter/outbound/oauth).

// builtinFlow enumerates the login flows in the source provider defs.
type builtinFlow string

const (
	flowCodePKCE = "authorization_code_pkce"
	flowCode     = "authorization_code"
	flowDevice   = "device_code"
)

// builtinOAuth is the first-party login config for one provider.
type builtinOAuth struct {
	clientID     string
	clientSecret string
	authorizeURL string
	tokenURL     string
	deviceURL    string
	scopes       []string
	flow         builtinFlow
}

// builtinOAuthByID is the embedded login config registry (item 1).
var builtinOAuthByID = map[string]builtinOAuth{
	"claude":              {clientID: "9d1c250a-e61b-44d9-88ed-5944d1962f5e", authorizeURL: "https://claude.ai/oauth/authorize", tokenURL: "https://api.anthropic.com/v1/oauth/token", flow: flowCodePKCE, scopes: []string{"org:create_api_key", "user:profile", "user:inference"}},
	"codex":               {clientID: "app_EMoamEEZ73f0CkXaXp7hrann", authorizeURL: "https://auth.openai.com/oauth/authorize", tokenURL: "https://auth.openai.com/oauth/token", flow: flowCodePKCE, scopes: []string{"openid", "profile", "email", "offline_access"}},
	"chatgpt":             {clientID: "dynamic_agent_client", authorizeURL: "https://auth.openai.com/api/accounts/authorize", tokenURL: "https://auth.openai.com/api/accounts/oauth/token", flow: flowCodePKCE},
	"xai":                 {clientID: "b1a00492-073a-47ea-816f-4c329264a828", authorizeURL: "https://auth.x.ai/oauth2/authorize", tokenURL: "https://auth.x.ai/oauth2/token", flow: flowCodePKCE, scopes: []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access"}},
	"grok-cli":            {clientID: "b1a00492-073a-47ea-816f-4c329264a828", tokenURL: "https://auth.x.ai/oauth2/token", deviceURL: "https://auth.x.ai/oauth2/device/code", flow: flowDevice, scopes: []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access", "conversations:read", "conversations:write"}},
	"github":              {clientID: "Iv1.b507a08c87ecfe98", authorizeURL: "https://github.com/login/oauth/authorize", tokenURL: "https://github.com/login/oauth/access_token", deviceURL: "https://github.com/login/device/code", flow: flowDevice, scopes: []string{"read:user"}},
	"iflow":               {clientID: "10009311001", clientSecret: "4Z3YjXycVsQvyGF1etiNlIBB4RsqSDtW", authorizeURL: "https://iflow.cn/oauth", tokenURL: "https://iflow.cn/oauth/token", flow: flowCode},
	"gemini":              {clientID: "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", clientSecret: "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", authorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", tokenURL: "https://oauth2.googleapis.com/token", flow: flowCode, scopes: []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile"}},
	"gemini-cli":          {clientID: "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", clientSecret: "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", authorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", tokenURL: "https://oauth2.googleapis.com/token", flow: flowCode, scopes: []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile"}},
	"kimi":                {clientID: "17e5f671-d194-4dfb-9706-5516cb48c098", tokenURL: "https://auth.kimi.com/api/oauth/token", deviceURL: "https://auth.kimi.com/api/oauth/device_authorization", flow: flowDevice},
	"muse":                {clientID: "1031625952748946", tokenURL: "https://auth.meta.com/oidc/device/token/", deviceURL: "https://auth.meta.com/oidc/device/authorization/", flow: flowDevice},
	"nous":                {clientID: "hermes-cli", tokenURL: "https://portal.nousresearch.com/api/oauth/token", deviceURL: "https://portal.nousresearch.com/api/oauth/device/code", flow: flowDevice, scopes: []string{"inference:invoke", "inference:mint_agent_key"}},
	"minimax-code":        {clientID: "mcode-public", tokenURL: "https://account.minimax.cn/oauth2/token", deviceURL: "https://account.minimax.cn/oauth2/device/code", flow: flowDevice},
	"minimax-code-global": {clientID: "mcode-public", tokenURL: "https://account.minimax.io/oauth2/token", deviceURL: "https://account.minimax.io/oauth2/device/code", flow: flowDevice},
	"opencode-go":         {clientID: "opencode-cli", tokenURL: "https://opencode.ai/console/auth/device/token", deviceURL: "https://opencode.ai/console/auth/device/code", flow: flowDevice},
	"opencode-zen":        {clientID: "opencode-cli", tokenURL: "https://opencode.ai/console/auth/device/token", deviceURL: "https://opencode.ai/console/auth/device/code", flow: flowDevice},
	"cline":               {clientID: "", authorizeURL: "https://api.cline.bot/api/v1/auth/authorize", tokenURL: "https://api.cline.bot/api/v1/auth/token", flow: flowCode},
	"clinepass":           {clientID: "", authorizeURL: "https://api.cline.bot/api/v1/auth/authorize", tokenURL: "https://api.cline.bot/api/v1/auth/token", flow: flowCode},
	"windsurf":            {clientID: "3GUryQ7ldAeKEuD2obYnppsnmj58eP5u", authorizeURL: "https://www.windsurf.com/windsurf/signin", tokenURL: "https://server.codeium.com", flow: flowCode},
	"glm":                 {tokenURL: "https://api.z.ai", deviceURL: "https://zcode.z.ai/api/v1/oauth/cli/init", flow: flowDevice},
	"kilocode":            {tokenURL: "https://api.kilo.ai", deviceURL: "https://api.kilo.ai/api/device-auth/codes", flow: flowDevice},
	"freepi":              {tokenURL: "https://api.freepi.ai/auth/token", deviceURL: "https://api.freepi.ai/auth/github/device", flow: flowDevice},
	// Agentastic's sign-in is a page rather than an OAuth endpoint, so its
	// authorize URL is built in outbound/oauth and its exchange uses
	// grant_type=pkce.
	"agentastic": {authorizeURL: "https://www.agentastic.com/signup", tokenURL: "https://auth.agentastic.ai/auth/v1/token", flow: flowCodePKCE},
	// Custom-flow providers fully ported in outbound/oauth (item 1): add here so
	// the embedded first-party config is exposed at the catalog level too.
	"qoder":          {tokenURL: "https://openapi.qoder.sh/api/v1/deviceToken/poll", deviceURL: "https://openapi.qoder.sh/api/v1/deviceToken/poll", flow: flowDevice},
	"qoder-cn":       {tokenURL: "https://openapi.qoder.com.cn/api/v1/deviceToken/poll", deviceURL: "https://openapi.qoder.com.cn/api/v1/deviceToken/poll", flow: flowDevice},
	"opendesign":     {clientID: "", tokenURL: "https://amr-api.open-design.ai/api/v1", deviceURL: "https://amr-api.open-design.ai/api/v1", flow: flowDevice},
	"kiro":           {clientID: "kiro-oauth-client", authorizeURL: "https://oidc.us-east-1.amazonaws.com/device_authorization", tokenURL: "https://oidc.us-east-1.amazonaws.com/token", deviceURL: "https://oidc.us-east-1.amazonaws.com/device_authorization", flow: flowDevice, scopes: []string{"codewhisperer:completions", "codewhisperer:analysis", "codewhisperer:conversations"}},
	"codebuddy-cn":   {tokenURL: "https://copilot.tencent.com/v2/plugin/auth/token", deviceURL: "https://copilot.tencent.com/v2/plugin/auth/token", flow: flowDevice},
	"codebuddy-intl": {tokenURL: "https://www.codebuddy.ai/v2/plugin/auth/token", deviceURL: "https://www.codebuddy.ai/v2/plugin/auth/token", flow: flowDevice},
	"antigravity":    {clientID: "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com", clientSecret: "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", authorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", tokenURL: "https://oauth2.googleapis.com/token", flow: flowCodePKCE, scopes: []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile", "https://www.googleapis.com/auth/aicode", "https://www.googleapis.com/auth/cclog", "https://www.googleapis.com/auth/experimentsandconfigs"}},
	"google-ai-plan": {clientID: "680186431664-n77kagmc2shlutibutg718vdv027dpl1.apps.googleusercontent.com", clientSecret: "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", authorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", tokenURL: "https://oauth2.googleapis.com/token", flow: flowCodePKCE, scopes: []string{"openid", "email", "profile", "https://www.googleapis.com/auth/generative-language.peruserquota"}},
	"zed":            {authorizeURL: "https://zed.dev/native_app_signin", flow: flowCode},
	"kimchi":         {authorizeURL: "https://app.kimchi.dev/cli-auth", tokenURL: "https://api.cast.ai/v1/llm/openai/supported-providers", flow: flowCode},
	"trae":           {clientID: "ono9krqynydwx5", flow: flowCode, authorizeURL: "https://api.marscode.com/cloudide/api/v3/trae/oauth/ExchangeToken", tokenURL: "https://api.marscode.com/cloudide/api/v3/trae/oauth/ExchangeToken"},
}

// BuiltinOAuth returns the embedded first-party login config for id.
func BuiltinOAuth(id string) (catalog.OAuthConfig, bool) {
	b, ok := builtinOAuthByID[id]
	if !ok {
		return catalog.OAuthConfig{}, false
	}
	oc := catalog.OAuthConfig{ClientID: b.clientID, ClientSecret: b.clientSecret,
		AuthorizeURL: b.authorizeURL, TokenURL: b.tokenURL, DeviceCodeURL: b.deviceURL,
		Scopes: b.scopes}
	switch b.flow {
	case flowCodePKCE:
		oc.UsePKCE = true
	case flowDevice:
		oc.TokenURL = b.tokenURL
	}
	return oc, true
}

// BuiltinOAuthIDs lists provider IDs with an embedded login config.
func BuiltinOAuthIDs() []string {
	ids := make([]string, 0, len(builtinOAuthByID))
	for id := range builtinOAuthByID {
		ids = append(ids, id)
	}
	return ids
}
