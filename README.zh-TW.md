<h1 align="center"><img src="web/logo.jpg" alt="Tongtou Matrix" width="36" valign="bottom" />&nbsp;Tongtou Matrix · 通透矩陣</h1>

![版本 v0.8.0](https://img.shields.io/badge/version-v0.8.0-blue)

[English](README.md) · [简体中文](README.zh-CN.md) · 繁體中文

通透矩陣是整合不同供應商 AI 工具的本機三窗格工作台。你可以指派工作、彙整獨立審查意見，並使用 `tongtou` CLI 封存和驗證證據。

## 快速開始

請擇一安裝。原始碼也可在 [Gitee 鏡像站](https://gitee.com/tongtou-matrix/tongtou-matrix)查閱。

**macOS / Linux**

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
```

**Windows PowerShell**（交叉編譯預覽）

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

**npm**

```bash
npm i -g tongtou-matrix
```

**npm（npmmirror 鏡像站）**

```bash
npm i -g tongtou-matrix --registry=https://registry.npmmirror.com
```

將 `tongtou` 加入 `PATH` 後，確認版本、執行離線示範，再開啟瀏覽器工作台。

```bash
tongtou --version && tongtou demo && tongtou web --open
```

安裝指令碼會顯示安裝目錄。如果 Windows PowerShell 找不到 `tongtou`，可將 `$HOME\.tongtou\bin` 加入 `PATH`，或從該目錄執行 `tongtou.exe`。使用 Windows PowerShell 5.1 時，請逐一執行上面三個指令。

示範包含四項離線檢查，無須登入或連線。開啟工作台後，可使用已安裝且受支援的 CLI、API 金鑰或本機 Ollama 選擇陣容，執行任務，再視需要進行跨供應商審查與封存。

[![通透矩陣三窗格工作台](docs/media/workbench-zh.png)](docs/media/workbench-zh.mp4)

## 主要功能

- **瀏覽器工作台。** 服務監聽本機回送位址，可設定一位主筆和兩位審查者。簡單問題可交由單一席位回答，也可徵詢其他席位的意見。快速徵詢會標示為**未表決**。
- **跨供應商審查。** 正式審查包含獨立審視、交叉提問與表決。網頁版在首次表決後最多進行三輪修訂與複審。結論會反映實際接受同一份草稿的審查者，審查未齊時會明確標示。
- **終端機工作區。** `tongtou trio` 透過 iTerm2 原生窗格或 tmux 啟動所選的已安裝 CLI。預設陣容為 AGY、Grok 和 Codex。三席皆可替換，也可視需要呼叫第四席 Claude。
- **本機協作與證據。** 透過本機匯流排交換任務和審查意見，使用監控程序觀察工作階段，遮蔽輸入中的敏感資料，並建立和驗證簽署過的證據套件。CLI 與網頁資源隨單一 Go 執行檔發行。
- **合規簡報橋與專案章程。** 支援面向 8 家官方網頁模型的雙向脫敏簡報橋（零網頁自動化、macOS/Linux 支援零 Token 歸檔與純對話席位盲審派發 + 終位元組複核），並支援失敗關閉的純展示 `.tongtou/charter.toml` 自訂。
- **多 Worktree 並行與受控本機測試證據（`v0.8.0`）。** 支援本機兄弟目錄多 Worktree 建立、獨立分頁並行切換與受保護清理；支援明確授權執行白名單本機測試，結果與 `(HEAD, Diff SHA-256)` 強綁定並獨立封印，搭配 Web 底部 `running` 程序列與一鍵關閉全部特權。

## 預設三席陣容（可替換）

| 終端機席位 | 預設 CLI | 分工 |
| --- | --- | --- |
| 左側 | `agy`（Gemini 4 Neon） | 主筆。拆解工作、協調席位並彙整稿件。 |
| 右上 | `grok`（Grok 4.7） | 審查者 A。獨立審查架構與通訊協定邊界。 |
| 右下 | `codex`（GPT-6.3-Astra） | 審查者 B。獨立審查後端行為、並行處理與資安。 |
| 視需要呼叫 | AGY 內建 Claude 或官方 `claude` | 第四席，可協助審查或擬定計畫。 |

- **終端機 CLI 選項**為 AGY、Grok、Codex、Claude Code、Gemini CLI、Qwen CLI 和 Kimi CLI。
- **內建 API 與本機預設**包括 DeepSeek、通義千問 Qwen、Kimi、智譜 GLM、MiniMax、豆包 Doubao、OpenAI、xAI Grok、Google Gemini 與本機 Ollama（`127.0.0.1:11434`，無須 API 金鑰）。

執行 `tongtou seats` 可查詢本機 CLI，並列出 API 與本機模型預設。

## 常用指令

| 指令 | 用途 |
| --- | --- |
| `tongtou web --open` | 開啟工作台，預設位址為 `127.0.0.1:17788`。可用 `--locale en` 或 `--locale zh-CN` 設定介面語言。 |
| `tongtou trio [-c] [--autonomous]` | 啟動或繼續三窗格終端機工作區。 |
| `tongtou watch --session SID [--autonomous]` | 監控終端機工作階段。自主處理須明確啟用。 |
| `tongtou bus send / read / wait / seal / status` | 透過本機匯流排交換和封存訊息。 |
| `tongtou peer "<任務說明>" [--converge]` | 向使用中的工作階段徵詢意見，或用 `--converge` 發起正式審查。 |
| `tongtou blade --diff` | 呼叫第四席審查目前的差異。 |
| `tongtou demo [--json]` | 離線檢查資料遮蔽、跨供應商審查、竄改偵測與證據簽章驗證。 |
| `tongtou update [--check]` | 檢查更新，或安裝已通過 Ed25519 簽章驗證的更新。 |

<details>
<summary><strong>三種審查模式與表決結果</strong></summary>

- **單一席位回答**。將小問題或單項修改交給主筆。
- **快速徵詢**。用 `tongtou peer` 徵詢其他席位一輪意見，結果會標示為**未表決**。
- **正式審查與封存**。用 `tongtou peer --converge` 發起獨立審查、交叉提問與表決。網頁版在首次表決後最多進行三輪修訂與複審。通過票會繫結稿件的 16 字元 SHA-256 摘要。完整審查須由主筆採納，且兩位審查者均表決通過。缺票時會顯示審查未齊。

</details>

<details>
<summary><strong>受控自主模式</strong></summary>

- **預設關閉**。終端機監控程序會觀察程序異常終止、確認提示、上下文壓縮與停滯。
- **受控自主模式（`--autonomous` 或工具列中的自主開關）**。偏好按工作目錄儲存。自 `v0.8.0` 起，螢幕文字**絕不**自動核准任何寫入、指令、測試或連線動作（所有 CLI 確認提示均須手動確認，升級後舊版自動核准偏好將自動降級關閉並顯示一次性遷移提示）。明確啟用僅允許自有空殼程序每席最多重新啟動兩次，並可隨時一鍵關閉全部特權或以 `TONGTOU_DISABLE_PRIVILEGED=1` 立即停用。

</details>

## 授權條款

`FSL-1.1-Apache-2.0` 條款請見 [LICENSE](LICENSE)。
