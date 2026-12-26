package translator

import "strconv"

// ThinkingLabel names a request's reasoning setting for the console log:
// "high", "10k", "auto", "off", or "" when it has none.
func ThinkingLabel(body map[string]any) string {
	in := extractThinking(body)
	if in == nil {
		return ""
	}
	switch in.mode {
	case "none":
		return "off"
	case "level":
		return in.level
	case "budget":
		if in.budget >= 1000 {
			return strconv.Itoa((in.budget+500)/1000) + "k"
		}
		return strconv.Itoa(in.budget)
	}
	return in.mode
}
