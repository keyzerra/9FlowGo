package upstream

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

// Port of the short-final heuristics of 9router open-sse/executors/kiro.js: a
// turn whose whole answer only announces what the model is about to do next is
// retried once, because the work it promised never happened.

const kiroShortFinalMaxChars = 800

var (
	kiroShortFuture = regexp.MustCompile(`^(?:(?:(?:現在|接著|接下來|下一步)[，,:：\s]*(?:我(?:只)?(?:會|要|將|再)?\s*)?|我只再)(?:補|查|確認|驗證|追(?:查|蹤)?|繼續|檢查|測試)|我(?:會|要|將)(?:再|重新)?(?:補(?:齊|查)?|抓取|查(?:詢)?|確認|驗證|追(?:查|蹤)?|繼續|檢查|測試)|(?i:(?:(?:next|now|then)\b[\s,:-]*)?(?:i(?:'ll| will| am going to| need to)|let me)\s+(?:verify|check|confirm|validate|investigate|trace|continue|follow up|test)\b))`)
	// Tied to the one whole-response signature seen in the wild: broader
	// Chinese progress heuristics flagged completed findings as unfinished.
	kiroObservedFuture = regexp.MustCompile(`^目前證據顯示[\s\S]{1,700}[。.!?；;]\s*最後補查\s+504\s+access\s+log[，,]\s*確認\s+host[／/]路徑與是否為集中流量[。.!]?$`)
	kiroEnglishFuture  = regexp.MustCompile(`(?i)^(?:(?:next|now|then)\b[\s,:-]*)?(?:i(?:'ll| will| am going to| need to)|let me)\s+(?:verify|check|confirm|validate|investigate|trace|continue|follow up|test)\b`)
	kiroEnglishResult  = regexp.MustCompile(`(?i)(?:[:;\n]|[.!?]\s+\S|\b(?:status|checksum|response|deployment)\s+(?:is|are|was|were|matches?|equals?|returned)\b)`)
	kiroChineseFuture  = regexp.MustCompile(`^(?:(?:現在|接著|接下來|下一步)[，,:：\s]*(?:我(?:只)?(?:會|要|將|再)?\s*)?|我只再|我(?:會|要|將)(?:再|重新)?)(?:補|抓取|查|確認|驗證|追|繼續|檢查|測試)`)
	kiroChineseResult  = regexp.MustCompile(`(?:[。！？]\s*\S|(?:版本|狀態|回應|結果|部署|校驗碼)(?:是|為|等於|顯示))`)
	kiroUserWait       = regexp.MustCompile(`(?i)(?:請(?:你|先)|你(?:先|需要|可以|提供|確認|批准|允許)|等待(?:你|使用者)|等你|核准|同意|授權|\b(?:after|when|once)\s+you\b|\byour\s+(?:approval|confirmation|permission|input)\b|\bwait(?:ing)?\s+for\s+you\b|\bplease\s+(?:approve|confirm|provide|send)\b)`)
	kiroCompletedFinal = regexp.MustCompile(`(?i)(?:已(?:經)?完成|完成(?:了|驗證|確認)|修復完成|確認無誤|驗證(?:完成|通過)|測試(?:均)?通過|結論|總結|\b(?:done|completed|fixed|verified|confirmed|passed|in conclusion|summary)\b|\b(?:is|are) complete\b)`)
	kiroResultEvidence = regexp.MustCompile(`(?i)(?:顯示|發現|因此|成功|失敗|正常|無錯誤|沒有錯誤|\b(?:found|shows?|showed|because|therefore|succeeded|failed|healthy|green|no errors?)\b)`)
)

// kiroShortFutureAction reports whether the answer is only a promise.
func kiroShortFutureAction(value string) bool {
	text := strings.ReplaceAll(strings.TrimSpace(value), "\u2019", "'")
	if kiroObservedFuture.MatchString(text) {
		return true
	}
	// A promise that also reports a result is a real answer.
	if kiroEnglishFuture.MatchString(text) && kiroEnglishResult.MatchString(text) {
		return false
	}
	if kiroChineseFuture.MatchString(text) && kiroChineseResult.MatchString(text) {
		return false
	}
	return text != "" && len(utf16.Encode([]rune(text))) <= kiroShortFinalMaxChars &&
		kiroShortFuture.MatchString(text) && !kiroUserWait.MatchString(text) &&
		!kiroCompletedFinal.MatchString(text) && !kiroResultEvidence.MatchString(text)
}
