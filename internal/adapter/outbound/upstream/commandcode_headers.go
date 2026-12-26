package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
)

// Port of 9router open-sse/shared/commandCodeHeaders.js: the per-process and
// per-session part of the official CLI's identity.

var (
	ccCaps = []struct {
		re *regexp.Regexp
		to string
	}{
		{regexp.MustCompile(`([A-Z]{2,})(\d+)`), "$1 $2"},
		{regexp.MustCompile(`([a-z\d]+)([A-Z]{2,})`), "$1 $2"},
		{regexp.MustCompile(`([a-z\d])([A-Z])`), "$1 $2"},
		{regexp.MustCompile(`([A-Z]+)([A-Z][a-rt-z\d]+)`), "$1 $2"},
	}
	ccNonSlug = regexp.MustCompile(`[^a-z\d]+`)
	// Replacements of @sindresorhus/slugify, then the accented Latin letters
	// that NFD decomposition reduces to their base letter.
	ccLatin = strings.NewReplacer(append([]string{
		"&", " and ", "🦄", " unicorn ", "♥", " love ",
		"ß", "ss", "ẞ", "Ss", "ä", "ae", "Ä", "Ae", "ö", "oe", "Ö", "Oe", "ü", "ue", "Ü", "Ue",
		"Æ", "AE", "æ", "ae", "Ø", "O", "ø", "o", "Œ", "OE", "œ", "oe",
		"Ð", "D", "ð", "d", "Đ", "D", "đ", "d", "Þ", "TH", "þ", "th", "Ł", "L", "ł", "l", "ı", "i",
	}, foldPairs()...)...)

	commandCodeWorkingDir, _ = os.Getwd()
	commandCodeProjectSlug   = slugifyPath(commandCodeWorkingDir)
)

func foldPairs() []string {
	var out []string
	for base, letters := range map[string]string{
		"A": "ÀÁÂÃÅĀĂĄǍ", "a": "àáâãåāăąǎ", "C": "ÇĆĈĊČ", "c": "çćĉċč", "D": "Ď", "d": "ď",
		"E": "ÈÉÊËĒĔĖĘĚẼ", "e": "èéêëēĕėęěẽ", "G": "ĜĞĠĢ", "g": "ĝğġģ", "H": "Ĥ", "h": "ĥ",
		"I": "ÌÍÎÏĨĪĬĮİǏ", "i": "ìíîïĩīĭįǐ", "J": "Ĵ", "j": "ĵ", "K": "Ķ", "k": "ķ", "L": "ĹĻĽ", "l": "ĺļľ",
		"N": "ÑŃŅŇ", "n": "ñńņň", "O": "ÒÓÔÕŌŎŐǑƠ", "o": "òóôõōŏőǒơ", "R": "ŔŖŘ", "r": "ŕŗř",
		"S": "ŚŜŞŠȘ", "s": "śŝşšș", "T": "ŢŤȚ", "t": "ţťț", "U": "ÙÚÛŨŪŬŮŰŲǓƯ", "u": "ùúûũūŭůűųǔư",
		"W": "Ŵ", "w": "ŵ", "Y": "ÝŶŸ", "y": "ýŷÿ", "Z": "ŹŻŽ", "z": "źżž",
	} {
		for _, r := range letters {
			out = append(out, string(r), base)
		}
	}
	return out
}

// slugifyPath: "/home/u/My Project" → "home-u-my-project".
func slugifyPath(v string) string {
	v = ccLatin.Replace(v)
	for _, c := range ccCaps {
		v = c.re.ReplaceAllString(v, c.to)
	}
	return strings.Trim(ccNonSlug.ReplaceAllString(strings.ToLower(v), "-"), "-")
}

// commandCodeSessionUUID gives a stable session a UUID-shaped id.
func commandCodeSessionUUID(sessionID string) string {
	if sessionID == "" {
		return copilotRequestID()
	}
	sum := sha256.Sum256([]byte(sessionID))
	h := []byte(hex.EncodeToString(sum[:]))
	variant := "89ab"[sum[8]>>4&3]
	return string(h[:8]) + "-" + string(h[8:12]) + "-4" + string(h[13:16]) + "-" + string(variant) + string(h[17:20]) + "-" + string(h[20:32])
}
