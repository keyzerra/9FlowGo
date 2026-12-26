package upstream

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of the kimiHeaders hook in 9router open-sse/executors/default.js plus
// buildKimiHeaders in config/appConstants.js, and of executors/kimi.js, whose
// only job is to swap the transport when the credential is a Moonshot platform
// key rather than a Kimi Code one (see resolveURL).

// KimiCodeAPIKeyPrefix marks a Kimi Code key; anything else is a Moonshot
// platform key (KIMI_CODE_API_KEY_PREFIX).
const KimiCodeAPIKeyPrefix = "sk-kimi-"

// IsKimiPlatformAPIKey mirrors isKimiPlatformApiKey.
func IsKimiPlatformAPIKey(apiKey string) bool {
	return apiKey != "" && !strings.HasPrefix(apiKey, KimiCodeAPIKeyPrefix)
}

// kimiDeviceModel maps the JS platform()/arch() to a device-model string.
func kimiDeviceModel() string {
	arch := runtime.GOARCH
	switch arch { // Node's names, as the Kimi CLI sends them
	case "amd64":
		arch = "x64"
	case "386":
		arch = "ia32"
	}
	switch runtime.GOOS {
	case "darwin":
		return "macOS " + arch
	case "windows":
		return "Windows " + arch
	case "linux":
		return "Linux " + arch
	default:
		return runtime.GOOS + " " + arch
	}
}

// kimiHostname mirrors the JS hostname() (falls back to "unknown").
func kimiHostname() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "unknown"
}

// KimiAppVersion is reported as X-Msh-Version (getAppPackageVersion()).
var KimiAppVersion = "0.6.5"

// BuildKimiHeaders mirrors buildKimiHeaders: the X-Msh-* headers the Kimi Code
// OAuth and chat paths expect. deviceId stays stable per connection; an empty
// one falls back to a timestamp id, as in the original.
func BuildKimiHeaders(deviceID string) map[string]string {
	resolved := strings.TrimSpace(deviceID)
	if resolved == "" {
		resolved = "kimi-" + fmt.Sprint(time.Now().UTC().UnixMilli())
	}
	return map[string]string{
		"X-Msh-Platform":     "9router",
		"X-Msh-Version":      KimiAppVersion,
		"X-Msh-Device-Name":  kimiHostname(),
		"X-Msh-Device-Model": kimiDeviceModel(),
		"X-Msh-Device-Id":    resolved,
	}
}

// applyKimiHeaders adds the hook's headers to a Kimi Code request. The platform
// transport clears the hooks in the original (auth.hooks: []), so a request to
// api.moonshot.ai carries none of them.
func applyKimiHeaders(req *http.Request, call port.UpstreamCall) {
	if call.Provider.ID != "kimi" || !strings.Contains(req.URL.Host, "api.kimi.com") {
		return
	}
	for k, v := range BuildKimiHeaders(psdString(call, "deviceId")) {
		req.Header.Set(k, v)
	}
}
