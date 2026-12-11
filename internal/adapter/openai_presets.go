package adapter

type OpenAICompatPreset struct {
	Name, Provider, BaseURL, DefaultModel, APIKeyEnv string
	LocalLoopback, RequiresAPIKey, ZeroCostLocal     bool
}

var openAICompatPresets = [...]OpenAICompatPreset{
	{"deepseek", "deepseek", "https://api.deepseek.com/v1", "deepseek-chat", "TONGTOU_DEEPSEEK_API_KEY", false, true, false},
	{"qwen", "qwen", "https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen-plus", "TONGTOU_QWEN_API_KEY", false, true, false},
	{"kimi", "kimi", "https://api.moonshot.cn/v1", "moonshot-v1-auto", "TONGTOU_KIMI_API_KEY", false, true, false},
	{"ollama", "ollama", "http://127.0.0.1:11434/v1", "qwen2.5-coder:14b", "", true, false, true},
	{"glm", "glm", "https://open.bigmodel.cn/api/paas/v4", "glm-4-plus", "TONGTOU_GLM_API_KEY", false, true, false},
	{"minimax", "minimax", "https://api.minimaxi.com/v1", "MiniMax-M1", "TONGTOU_MINIMAX_API_KEY", false, true, false},
	{"doubao", "doubao", "https://ark.cn-beijing.volces.com/api/v3", "doubao-1-5-pro-32k", "TONGTOU_DOUBAO_API_KEY", false, true, false},
	{"openai", "openai", "https://api.openai.com/v1", "gpt-4.1", "TONGTOU_OPENAI_API_KEY", false, true, false},
	{"grok", "xai", "https://api.x.ai/v1", "grok-4", "TONGTOU_XAI_API_KEY", false, true, false},
	{"gemini", "google", "https://generativelanguage.googleapis.com/v1beta/openai", "gemini-2.5-pro", "TONGTOU_GEMINI_API_KEY", false, true, false},
}

func OpenAICompatPresets() []OpenAICompatPreset {
	return append([]OpenAICompatPreset(nil), openAICompatPresets[:]...)
}

func LookupOpenAICompatPreset(name string) (OpenAICompatPreset, bool) {
	for _, p := range openAICompatPresets {
		if p.Name == name {
			return p, true
		}
	}
	return OpenAICompatPreset{}, false
}
