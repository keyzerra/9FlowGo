package oauth

// Builtin OAuth configuration for providers whose refresh runtime and login
// flows ship in the binary. Mirrors the registry `oauth:` block
// (open-sse/providers/registry/*.js). Operator overrides (oauth-providers.json)
// win over these at integration time; see catalog.WithOAuthFile.

type refreshProfile struct {
	// bodyFormat: "json" sends {"grant_type","refresh_token","client_id",["client_secret"]}
	// in a JSON body; ""/"form" sends application/x-www-form-urlencoded.
	bodyFormat string
	// includeClientSecret defaults true when unset; false omits client_secret.
	includeClientSecret *bool
	// basicAuth true sends Authorization: Basic base64(clientId:clientSecret).
	basicAuth bool
	// kimiHeaders true adds the X-Msh-* headers.
	kimiHeaders bool
	// url overrides the default tokenUrl.
	url string
	// dedupKey partitions the dedup cache (defaults to the provider id).
	dedupKey string
}

type builtinOAuth struct {
	clientId               string
	clientSecret           string
	authorizeUrl           string
	tokenUrl               string
	refreshUrl             string
	deviceCodeUrl          string
	deviceUrl              string // minimax device/code endpoint
	stateUrl               string // codebuddy
	server                 string // opencode console base
	userInfoUrl            string // iflow/github/gemini profile fetch
	apiVersion             string // github X-GitHub-Api-Version
	userAgent              string // grok/kimi/grok-cli request UA + server profile
	referrer               string // grok-cli device referrer field
	agentKeyUrl            string // nous/muse post-exchange key mint endpoint
	inferenceBaseUrl       string // nous
	initiateUrl            string // kilocode device initiate
	apiBaseUrl             string // kilocode profile / glm business base
	cliInitUrl             string // glm
	cliPollUrl             string // glm
	businessLoginUrl       string // glm
	planApiKeyName         string // glm
	providerId             string // glm subset key ("zai")
	scope                  string // chatgpt (single scope string, not []string)
	resource               string // chatgpt (API resource aud)
	deviceTokenUrl         string // qoder device token poll
	loginUrl               string // qoder browser login
	webAppUrl              string // kimchi web app
	validationUrl          string // kimchi token validation
	webBaseUrl             string // zed web base (native_app_signin)
	cloudBaseUrl           string // zed cloud base
	defaultNativeAppPort   int
	rsaKeyExchange         bool     // zed: RSA native-app login
	onboardUserEndpoint    string   // antigravity
	eligibilityMode        string   // antigravity
	loadCodeAssistEndpoint string   // antigravity
	registerUrl            string   // kiro AWS SSO client register
	startUrl               string   // kiro AWS SSO start URL
	clientName             string   // kiro
	issuerUrl              string   // kiro
	platform               string   // codebuddy platform
	apiEndpoint            string   // antigravity v1internal api endpoint
	grantTypes             []string // kiro AWS SSO grant types
	exchangeTokenPath      string   // trae ExchangeToken path
	getUserInfoPath        string   // trae GetUserInfo path
	authorizationPath      string   // trae browser auth path
	loginGuidanceUrls      []string // trae GetLoginGuidance urls
	apiOrigins             []string // trae ExchangeToken/GetUserInfo allowlist
	defaultDeviceId        string   // trae
	defaultAppVersion      string   // trae
	defaultAppType         string   // trae
	defaultPluginVersion   string   // trae
	tokenLifetimeDays      int      // trae
	// windsurf (browser OAuth → RegisterUser → apiKey credential)
	authBaseUrl         string
	signInPath          string
	registerApiBaseUrl  string
	registerPath        string
	oneTimeAuthPath     string
	currentUserPath     string
	defaultApiServerUrl string
	scopes              []string
	flowType            string // "", "authorization_code_pkce", "authorization_code", "device_code"
	codeChallengeMethod string // "", "S256"
	fixedPort           int
	callbackPath        string
	extraAuthParams     map[string]string // registry oauth.extraParams
	copilotTokenUrl     string
	// extra fields used by handlers
	refreshLeadMs    int64 // feeds REFRESH_LEAD_MS
	maxRefreshAgeMs  int64
	trackRefreshAt   bool
	exchangeTokenURL string // trae
	clientType       string // codebuddy platform
	authorizeOnly    bool   // zed: no refresh possible (long-lived token)
	profile          *refreshProfile
}

var builtinOAuthByID = map[string]builtinOAuth{
	"claude": {clientId: "9d1c250a-e61b-44d9-88ed-5944d1962f5e", authorizeUrl: "https://claude.ai/oauth/authorize", tokenUrl: "https://api.anthropic.com/v1/oauth/token", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", scopes: []string{"org:create_api_key", "user:profile", "user:inference"}, refreshLeadMs: 14400000,
		profile: &refreshProfile{bodyFormat: "json", includeClientSecret: boolPtr(false), dedupKey: "claude"}},
	"codex": {clientId: "app_EMoamEEZ73f0CkXaXp7hrann", authorizeUrl: "https://auth.openai.com/oauth/authorize", tokenUrl: "https://auth.openai.com/oauth/token", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", scopes: []string{"openid", "profile", "email", "offline_access"}, fixedPort: 1455, callbackPath: "/auth/callback", extraAuthParams: map[string]string{"id_token_add_organizations": "true", "codex_cli_simplified_flow": "true", "originator": "codex_cli_rs"}, refreshLeadMs: 600000, maxRefreshAgeMs: 691200000, trackRefreshAt: true},
	"github": {clientId: "Iv1.b507a08c87ecfe98", authorizeUrl: "https://github.com/login/oauth/authorize", deviceCodeUrl: "https://github.com/login/device/code", tokenUrl: "https://github.com/login/oauth/access_token", flowType: "device_code", scopes: []string{"read:user"}, copilotTokenUrl: "https://api.github.com/copilot_internal/v2/token", userInfoUrl: "https://api.github.com/user", apiVersion: "2022-11-28", userAgent: "GitHubCopilotChat/0.26.7",
		profile: &refreshProfile{dedupKey: "github"}},
	"iflow": {clientId: "10009311001", clientSecret: "4Z3YjXycVsQvyGF1etiNlIBB4RsqSDtW", authorizeUrl: "https://iflow.cn/oauth", tokenUrl: "https://iflow.cn/oauth/token", userInfoUrl: "https://iflow.cn/api/oauth/getUserInfo", flowType: "authorization_code", refreshLeadMs: 86400000,
		profile: &refreshProfile{basicAuth: true, dedupKey: "iflow"}},
	"kimi": {clientId: "17e5f671-d194-4dfb-9706-5516cb48c098", deviceCodeUrl: "https://auth.kimi.com/api/oauth/device_authorization", tokenUrl: "https://auth.kimi.com/api/oauth/token", refreshUrl: "https://auth.kimi.com/api/oauth/token", flowType: "device_code", refreshLeadMs: 300000,
		profile: &refreshProfile{kimiHeaders: true, dedupKey: "kimi"}},
	"gemini":              {clientId: "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", clientSecret: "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", authorizeUrl: "https://accounts.google.com/o/oauth2/v2/auth", tokenUrl: "https://oauth2.googleapis.com/token", flowType: "authorization_code", codeChallengeMethod: "S256"},
	"gemini-cli":          {clientId: "681255809395-oo8ft2oprdrnp9e3aqf6av3hmdib135j.apps.googleusercontent.com", clientSecret: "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", authorizeUrl: "https://accounts.google.com/o/oauth2/v2/auth", tokenUrl: "https://oauth2.googleapis.com/token", userInfoUrl: "https://www.googleapis.com/oauth2/v1/userinfo", flowType: "authorization_code", codeChallengeMethod: "S256", scopes: []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile"}, refreshLeadMs: 300000},
	"antigravity":         {clientId: "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com", clientSecret: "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", authorizeUrl: "https://accounts.google.com/o/oauth2/v2/auth", tokenUrl: "https://oauth2.googleapis.com/token", userInfoUrl: "https://www.googleapis.com/oauth2/v2/userinfo", codeChallengeMethod: "S256", scopes: []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email", "https://www.googleapis.com/auth/userinfo.profile", "https://www.googleapis.com/auth/aicode", "https://www.googleapis.com/auth/cclog", "https://www.googleapis.com/auth/experimentsandconfigs"}, apiVersion: "v1internal", loadCodeAssistEndpoint: "https://cloudcode-pa.googleapis.com/v1internal:loadCodeAssist", onboardUserEndpoint: "https://cloudcode-pa.googleapis.com/v1internal:onboardUser", eligibilityMode: "FULL_ELIGIBILITY_CHECK", extraAuthParams: map[string]string{"access_type": "offline", "prompt": "consent"}, apiEndpoint: "https://daily-cloudcode-pa.googleapis.com", refreshLeadMs: 300000, flowType: "authorization_code_pkce"},
	"google-ai-plan":      {clientId: "680186431664-n77kagmc2shlutibutg718vdv027dpl1.apps.googleusercontent.com", clientSecret: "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", authorizeUrl: "https://accounts.google.com/o/oauth2/v2/auth", tokenUrl: "https://oauth2.googleapis.com/token", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", scopes: []string{"openid", "email", "profile", "https://www.googleapis.com/auth/generative-language.peruserquota"}},
	"kiro":                {clientId: "kiro-oauth-client", clientName: "kiro-oauth-client", registerUrl: "https://oidc.us-east-1.amazonaws.com/client/register", deviceUrl: "https://oidc.us-east-1.amazonaws.com/device_authorization", tokenUrl: "https://oidc.us-east-1.amazonaws.com/token", startUrl: "https://view.awsapps.com/start", clientType: "public", issuerUrl: "https://identitycenter.amazonaws.com/ssoins-722374e8c3c8e6c6", scopes: []string{"codewhisperer:completions", "codewhisperer:analysis", "codewhisperer:conversations"}, grantTypes: []string{"urn:ietf:params:oauth:grant-type:device_code", "refresh_token"}, refreshUrl: "https://prod.us-east-1.auth.desktop.kiro.dev/refreshToken", flowType: "device_code"},
	"xai":                 {clientId: "b1a00492-073a-47ea-816f-4c329264a828", authorizeUrl: "https://auth.x.ai/oauth2/authorize", tokenUrl: "https://auth.x.ai/oauth2/token", refreshUrl: "https://auth.x.ai/oauth2/token", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", scopes: []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access"}, fixedPort: 56121, callbackPath: "/callback", refreshLeadMs: 300000, userAgent: "grok-cli/9router"},
	"grok-cli":            {clientId: "b1a00492-073a-47ea-816f-4c329264a828", deviceCodeUrl: "https://auth.x.ai/oauth2/device/code", tokenUrl: "https://auth.x.ai/oauth2/token", refreshUrl: "https://auth.x.ai/oauth2/token", flowType: "device_code", scopes: []string{"openid", "profile", "email", "offline_access", "grok-cli:access", "api:access", "conversations:read", "conversations:write"}, refreshLeadMs: 300000, referrer: "grok-build", userAgent: grokCliUserAgent},
	"cline":               {clientId: "", authorizeUrl: "https://api.cline.bot/api/v1/auth/authorize", tokenUrl: "https://api.cline.bot/api/v1/auth/token", refreshUrl: "https://api.cline.bot/api/v1/auth/refresh", flowType: "authorization_code"},
	"clinepass":           {clientId: "", authorizeUrl: "https://api.cline.bot/api/v1/auth/authorize", tokenUrl: "https://api.cline.bot/api/v1/auth/token", refreshUrl: "https://api.cline.bot/api/v1/auth/refresh", flowType: "authorization_code"},
	"codebuddy-cn":        {stateUrl: "https://copilot.tencent.com/v2/plugin/auth/state", tokenUrl: "https://copilot.tencent.com/v2/plugin/auth/token", refreshUrl: "https://copilot.tencent.com/v2/plugin/auth/token/refresh", flowType: "device_code", userAgent: "CLI/2.63.2 CodeBuddy/2.63.2", platform: "CLI"},
	"codebuddy-intl":      {stateUrl: "https://www.codebuddy.ai/v2/plugin/auth/state", tokenUrl: "https://www.codebuddy.ai/v2/plugin/auth/token", refreshUrl: "https://www.codebuddy.ai/v2/plugin/auth/token/refresh", flowType: "device_code", userAgent: "IDE/2.63.2 CodeBuddy/2.63.2", platform: "ide"},
	"trae":                {clientId: "ono9krqynydwx5", clientSecret: "-", tokenUrl: "https://api.marscode.com/cloudide/api/v3/trae/oauth/ExchangeToken", exchangeTokenPath: "/cloudide/api/v3/trae/oauth/ExchangeToken", getUserInfoPath: "/cloudide/api/v3/trae/GetUserInfo", authorizationPath: "/authorization", loginGuidanceUrls: []string{"https://api.marscode.com/cloudide/api/v3/trae/GetLoginGuidance", "https://api.trae.ai/cloudide/api/v3/trae/GetLoginGuidance", "https://www.trae.ai/cloudide/api/v3/trae/GetLoginGuidance"}, apiOrigins: []string{"https://api.marscode.com", "https://api.trae.ai", "https://www.trae.ai", "https://www.marscode.com"}, defaultDeviceId: "0", defaultAppVersion: "3.5.54", defaultAppType: "stable", defaultPluginVersion: "local", tokenLifetimeDays: 14, flowType: "authorization_code", callbackPath: "/callback", userAgent: "Trae/1.0.0 antigravity-cockpit-tools"},
	"zed":                 {authorizeUrl: "https://zed.dev/native_app_signin", authorizeOnly: true, callbackPath: "/", webBaseUrl: "https://zed.dev", cloudBaseUrl: "https://cloud.zed.dev", defaultNativeAppPort: 58443, rsaKeyExchange: true, flowType: "authorization_code"},
	"windsurf":            {clientId: "3GUryQ7ldAeKEuD2obYnppsnmj58eP5u", authBaseUrl: "https://www.windsurf.com", signInPath: "/windsurf/signin", registerApiBaseUrl: "https://register.windsurf.com", registerPath: "/exa.seat_management_pb.SeatManagementService/RegisterUser", oneTimeAuthPath: "/exa.seat_management_pb.SeatManagementService/GetOneTimeAuthToken", currentUserPath: "/exa.seat_management_pb.SeatManagementService/GetCurrentUser", defaultApiServerUrl: "https://server.codeium.com", userAgent: "antigravity-cockpit-tools", flowType: "authorization_code", callbackPath: "/windsurf-auth-callback"},
	"minimax-code":        {clientId: "mcode-public", deviceUrl: "https://account.minimax.cn/oauth2/device/code", tokenUrl: "https://account.minimax.cn/oauth2/token", flowType: "device_code", refreshLeadMs: 600000},
	"minimax-code-global": {clientId: "mcode-public", deviceUrl: "https://account.minimax.io/oauth2/device/code", tokenUrl: "https://account.minimax.io/oauth2/token", flowType: "device_code", refreshLeadMs: 600000},
	"nous":                {clientId: "hermes-cli", deviceCodeUrl: "https://portal.nousresearch.com/api/oauth/device/code", tokenUrl: "https://portal.nousresearch.com/api/oauth/token", agentKeyUrl: "https://portal.nousresearch.com/api/oauth/agent-key", inferenceBaseUrl: "https://inference-api.nousresearch.com/v1", flowType: "device_code", scopes: []string{"inference:invoke", "inference:mint_agent_key"}},
	"muse":                {clientId: "1031625952748946", deviceCodeUrl: "https://auth.meta.com/oidc/device/authorization/", tokenUrl: "https://auth.meta.com/oidc/device/token/", flowType: "device_code"},
	"chatgpt":             {clientId: "dynamic_agent_client", authorizeUrl: "https://auth.openai.com/api/accounts/authorize", tokenUrl: "https://auth.openai.com/api/accounts/oauth/token", scope: "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct", resource: "https://api.openai.com/v1", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", fixedPort: 1456, callbackPath: "/auth/callback"},
	"opencode-go":         {clientId: "opencode-cli", server: "https://opencode.ai/console", deviceCodeUrl: "https://opencode.ai/console/auth/device/code", tokenUrl: "https://opencode.ai/console/auth/device/token", refreshUrl: "https://opencode.ai/console/auth/device/token", flowType: "device_code", refreshLeadMs: 300000, userAgent: "opencode/1.18.31"},
	"opencode-zen":        {clientId: "opencode-cli", server: "https://opencode.ai/console", deviceCodeUrl: "https://opencode.ai/console/auth/device/code", tokenUrl: "https://opencode.ai/console/auth/device/token", refreshUrl: "https://opencode.ai/console/auth/device/token", flowType: "device_code", refreshLeadMs: 300000, userAgent: "opencode/1.18.31"},
	"glm":                 {providerId: "zai", cliInitUrl: "https://zcode.z.ai/api/v1/oauth/cli/init", cliPollUrl: "https://zcode.z.ai/api/v1/oauth/cli/poll", businessLoginUrl: "https://api.z.ai/api/auth/z/login", apiBaseUrl: "https://api.z.ai", planApiKeyName: "zcode-api-key", flowType: "device_code"},
	"kilocode":            {initiateUrl: "https://api.kilo.ai/api/device-auth/codes", apiBaseUrl: "https://api.kilo.ai", flowType: "device_code"},
	// New entry: qoder (intl + cn) device flow.
	"qoder":    {deviceTokenUrl: "https://openapi.qoder.sh/api/v1/deviceToken/poll", userInfoUrl: "https://openapi.qoder.sh/api/v1/userinfo", loginUrl: "https://qoder.com/device/selectAccounts", flowType: "device_code"},
	"qoder-cn": {deviceTokenUrl: "https://openapi.qoder.com.cn/api/v1/deviceToken/poll", userInfoUrl: "https://openapi.qoder.com.cn/api/v1/userinfo", loginUrl: "https://qoder.com.cn/device/selectAccounts", flowType: "device_code"},
	// New entry: opendesign device flow.
	"opendesign": {apiBaseUrl: "https://amr-api.open-design.ai/api/v1", userAgent: "open-design-cli/1.0.0", flowType: "device_code"},
	"freepi":     {apiBaseUrl: "https://api.freepi.ai", flowType: "device_code"},
	// Agentastic signs in through a page; see agentastic_login.go.
	"agentastic": {authorizeUrl: "https://www.agentastic.com/signup", tokenUrl: "https://auth.agentastic.ai/auth/v1/token", flowType: "authorization_code_pkce", codeChallengeMethod: "S256", refreshLeadMs: 300000},
	// New entry: kimchi browser-token flow.
	"kimchi": {webAppUrl: "https://app.kimchi.dev", validationUrl: "https://api.cast.ai/v1/llm/openai/supported-providers", userInfoUrl: "https://app.kimchi.dev/api/v1/me", flowType: "browser_token"},
	// New entry: cursor import-token flow (tokens extracted from local SQLite).
	"cursor": {clientId: "cursor", flowType: "import_token"},
}

func boolPtr(b bool) *bool { return &b }

func (b builtinOAuth) refreshURL() string {
	if b.refreshUrl != "" {
		return b.refreshUrl
	}
	if b.exchangeTokenURL != "" {
		return b.exchangeTokenURL
	}
	return b.tokenUrl
}
