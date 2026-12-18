package adapter

// CommunityTemplates returns static starter templates for one-click creation in the UI.
// They are never mixed into the default provider list until explicitly added by the user.
func CommunityTemplates() []ProviderTemplate {
	return []ProviderTemplate{
		{
			Spec: ProviderSpec{
				ID: "nvidia-nim", Label: "NVIDIA NIM", VendorFamily: "nvidia",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://integrate.api.nvidia.com/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "meta/llama-3.1-70b-instruct",
			},
			DescriptionZH: "NVIDIA NIM 云端推理 API（支持 Llama、DeepSeek、Nemotron 等）",
			DescriptionEN: "NVIDIA NIM hosted inference API (Llama, DeepSeek, Nemotron, etc.)",
			DocsURL:       "https://build.nvidia.com",
		},
		{
			Spec: ProviderSpec{
				ID: "openrouter", Label: "OpenRouter", VendorFamily: "gateway",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://openrouter.ai/api/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "anthropic/claude-sonnet-4",
				ExtraHeaders: map[string]string{"X-Title": "Tongtou Matrix"},
			},
			DescriptionZH: "OpenRouter 多模型聚合网关",
			DescriptionEN: "OpenRouter unified multi-model gateway",
			DocsURL:       "https://openrouter.ai/docs",
		},
		{
			Spec: ProviderSpec{
				ID: "siliconflow", Label: "SiliconFlow 硅基流动", VendorFamily: "gateway",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://api.siliconflow.cn/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "deepseek-ai/DeepSeek-V3",
			},
			DescriptionZH: "硅基流动 OpenAI 兼容推理接口",
			DescriptionEN: "SiliconFlow OpenAI-compatible inference endpoint",
			DocsURL:       "https://docs.siliconflow.cn",
		},
		{
			Spec: ProviderSpec{
				ID: "together", Label: "Together AI", VendorFamily: "gateway",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://api.together.xyz/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "meta-llama/Llama-3.3-70B-Instruct-Turbo",
			},
			DescriptionZH: "Together AI 开源模型推理 API",
			DescriptionEN: "Together AI hosted open-weight model API",
			DocsURL:       "https://docs.together.ai",
		},
		{
			Spec: ProviderSpec{
				ID: "groq", Label: "Groq", VendorFamily: "groq",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://api.groq.com/openai/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "llama-3.3-70b-versatile",
			},
			DescriptionZH: "Groq LPU 超低延迟推理接口",
			DescriptionEN: "Groq LPU low-latency inference endpoint",
			DocsURL:       "https://console.groq.com/docs",
		},
		{
			Spec: ProviderSpec{
				ID: "azure-openai", Label: "Azure OpenAI", VendorFamily: "openai",
				Protocol: ProtocolOpenAIChat, BaseURL: "https://YOUR-RESOURCE.openai.azure.com/openai/v1",
				Auth: AuthModeHeader, AuthHeaderName: "api-key", RequiresAPIKey: true, DefaultModel: "gpt-4.1",
			},
			DescriptionZH: "Azure OpenAI（请替换 YOUR-RESOURCE，使用 api-key 请求头）",
			DescriptionEN: "Azure OpenAI (replace YOUR-RESOURCE; authenticates via api-key header)",
			DocsURL:       "https://learn.microsoft.com/azure/ai-services/openai/",
		},
		{
			Spec: ProviderSpec{
				ID: "anthropic-direct", Label: "Anthropic (Messages API)", VendorFamily: "anthropic",
				Protocol: ProtocolAnthropicMessages, BaseURL: "https://api.anthropic.com",
				Auth: AuthModeXAPIKey, RequiresAPIKey: true, DefaultModel: "claude-sonnet-4-5",
				APIVersion: "2023-06-01",
			},
			DescriptionZH: "Anthropic 原生 Messages API（支持流式与 thinking_delta）",
			DescriptionEN: "Native Anthropic Messages API (streaming & thinking_delta)",
			DocsURL:       "https://docs.anthropic.com",
		},
		{
			Spec: ProviderSpec{
				ID: "openai-responses", Label: "OpenAI (Responses API)", VendorFamily: "openai",
				Protocol: ProtocolOpenAIResponses, BaseURL: "https://api.openai.com/v1",
				Auth: AuthModeBearer, RequiresAPIKey: true, DefaultModel: "gpt-4.1",
			},
			DescriptionZH: "OpenAI Responses API（/responses 流式与推理强度）",
			DescriptionEN: "OpenAI Responses API (/responses streaming & reasoning effort)",
			DocsURL:       "https://platform.openai.com/docs/api-reference/responses",
		},
		{
			Spec: ProviderSpec{
				ID: "vllm-local", Label: "vLLM (Local)", VendorFamily: "local",
				Protocol: ProtocolOpenAIChat, BaseURL: "http://127.0.0.1:8000/v1",
				Auth: AuthModeNone, RequiresAPIKey: false, DefaultModel: "default",
			},
			DescriptionZH: "本地 vLLM OpenAI 兼容服务",
			DescriptionEN: "Local vLLM OpenAI-compatible server",
			DocsURL:       "https://docs.vllm.ai",
		},
		{
			Spec: ProviderSpec{
				ID: "lm-studio", Label: "LM Studio (Local)", VendorFamily: "local",
				Protocol: ProtocolOpenAIChat, BaseURL: "http://127.0.0.1:1234/v1",
				Auth: AuthModeNone, RequiresAPIKey: false, DefaultModel: "local-model",
			},
			DescriptionZH: "本地 LM Studio 服务",
			DescriptionEN: "Local LM Studio server",
			DocsURL:       "https://lmstudio.ai/docs",
		},
	}
}
