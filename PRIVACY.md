# Privacy

Tongtou Matrix is a local-first workbench with zero outbound analytics or
telemetry. Its web interface listens on loopback and uses a one-time code
to pair a browser. A host-only HttpOnly cookie lasts up to 30 minutes. Each
page keeps its own CSRF credential in memory. Legacy web.token files are
ignored and left untouched. Local history, transcripts, and diagnostic records stay on your machine
unless you choose to share or export them.

Bring your own subscriptions (BYOS): official CLI authentication remains managed
by the installed CLI. API keys supplied to the workbench are kept in session
memory, read from your environment, or, when explicitly requested and supported,
stored in the macOS OS Keychain. The local keychain index contains provider IDs,
not API keys. Tongtou Matrix does not upload credentials to a central service.

Local-first does not mean every operation is offline. Calling a cloud model sends
your prompt and attached context to the selected provider, with credentials used
to authenticate that request. Installed CLIs and providers have their own privacy
policies. Update downloads also require network access. Local Ollama requests go
to the configured local service.

When you configure optional metered DeepSeek or Moonshot/Kimi API keys, the
local workbench's `/quotas` check queries their official balance endpoints,
`https://api.deepseek.com/user/balance` and
`https://api.moonshot.cn/v1/users/me/balance`, using your own key.
HTTP redirects are disabled for these requests.

Review prompts, attachments, exported files, and issue reports before sharing.
Do not include keys, private transcripts, pairing codes, or session credentials. Report
suspected data exposure through [SECURITY.md](SECURITY.md).
