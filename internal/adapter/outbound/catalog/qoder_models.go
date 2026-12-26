package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Qoder provider ids: two sites with the same protocol and separate accounts.
const (
	QoderIntl = "qoder"
	QoderCN   = "qoder-cn"
)

// qoderProvider is 9router registry/qoder.js and qoder-cn.js.
func qoderProvider(id string) catalog.Provider {
	p := catalog.Provider{
		ID: id, Alias: "qd", Name: "Qoder", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, Executor: catalog.ExecutorQoder,
		BaseURL: "https://api3.qoder.sh/algo/api/v2/service/pro/sse/agent_chat_generation",
		Models: []catalog.Model{
			{ID: "ultimate", Name: "Ultimate"},
			{ID: "auto", Name: "Auto"},
			{ID: "performance", Name: "Performance"},
			{ID: "efficient", Name: "Efficient"},
			{ID: "lite", Name: "Lite"},
			{ID: "qmodel_38max", Name: "Qwen3.8-Max"},
			{ID: "qmodel_latest", Name: "Qwen3.7-Max"},
			{ID: "qmodel", Name: "Qwen3.7-Plus"},
			{ID: "qfmodel", Name: "Qwen3.8-Flash"},
			{ID: "kmodel_latest", Name: "Kimi-K3"},
			{ID: "kmodel", Name: "Kimi-K2.7-Code"},
			{ID: "gmodel", Name: "GLM-5.3"},
			{ID: "gfmodel", Name: "GLM-5.3-Flash"},
			{ID: "dmodel", Name: "DeepSeek-V4-Pro"},
			{ID: "dfmodel", Name: "DeepSeek-V4-Flash"},
			{ID: "mmodel", Name: "MiniMax-M3"},
		},
	}
	if id == QoderCN {
		p.Alias, p.Name = "qdcn", "Qoder CN"
		p.BaseURL = "https://gateway.qoder.com.cn/algo/api/v2/service/pro/sse/agent_chat_generation"
		return p
	}
	// Missing from many account catalogs: see QoderStaticModelConfig.
	p.Models = append(p.Models, catalog.Model{ID: "smodel", Name: "Sonus"}, catalog.Model{ID: "cmodel", Name: "Cantus"})
	return p
}

// QoderStaticModels are the models the per-account catalog often omits
// although upstream serves them, in listing order.
var QoderStaticModels = []catalog.Model{{ID: "smodel", Name: "Sonus"}, {ID: "cmodel", Name: "Cantus"}}

// QoderStaticModelConfig is the fallback model_config of a static model, or
// nil. A live catalog entry always wins.
func QoderStaticModelConfig(key string) map[string]any {
	for _, m := range QoderStaticModels {
		if m.ID == key {
			return map[string]any{"model": "", "format": "openai", "source": "system", "url": "", "key": key,
				"display_name": m.Name, "is_vl": true, "is_reasoning": true, "max_input_tokens": 180000.0}
		}
	}
	return nil
}
