<p align="center">
  <img src="https://tongtoumatrix.com/assets/logo-128.png" alt="通透矩陣 Tongtou Matrix" width="68" />
</p>
<h1 align="center">通透矩陣 Tongtou Matrix</h1>

![版本 v1.1.1](https://img.shields.io/badge/version-v1.1.1-blue)

[English](README.md) · [简体中文](README.zh-CN.md) · 繁體中文

通透矩陣（Tongtou Matrix）是一款本機三欄多模型 AI 程式開發工作台，命令列與 Web 介面隨同一個純 Go 執行檔發行（Web 服務僅監聽本機回環位址，預設 `127.0.0.1`，工作台零遙測；所選雲端請求直接發往對應服務商）。你可以按需邀請不同供應商的模型獨立交叉核驗關鍵結論與方案；經你授權後，具寫入權限的本機 CLI 可直接在既有專案中按受影響模組增量修改原生原始碼，省去手工拼接碎片程式碼的步驟。無本機寫入工具的純對話席位（雲端 HTTP API、自訂閘道、本機 HTTP Ollama 與網頁簡報橋）可參與規劃與審查，不直接修改本機檔案。Web 工作台可在你確認後執行支援的白名單本機測試預設並記錄對應的 Git `HEAD` 與差異摘要；請依實際建置與測試結果驗收。

## v1.1.1 新功能

可在入門精靈選擇「單席直聊」，向已安裝的 CLI 傳送唯讀訊息，不計獨立評審票。預設陣容固定為 AGY、Grok Build 和 Codex。在 Windows 上請核對位置與指紋後再核准本機安裝，更新後重新偵測。

### v1.1.0

- **核對每一票。** 正式三席審查會跨 CLI 與 API 核對供應商，要求來自三家不同的供應商。每一席都要確認同一份完整檔案，重新啟動後仍可查閱待處理事項。
- **中斷後追查進度。** 工作台會先記錄指令再送出請求。結果不明時會保留紀錄，等候核對，避免自動重送。
- **排入追問。** 席位忙碌時可先將追問加入佇列。閱讀時可切換 Markdown 原文與預覽，按 **Cmd/Ctrl+Shift+T** 可重新開啟上次關閉的對話。
- **選擇協作方式。** 純淨協作模式可要求中性語氣，無須修改 CLI 設定。僅加入提示詞前綴的連線仍可能受到原有設定影響。Codex 與 Claude 可分別啟用[持久連線](internal/adapter/README.md#persistent-cli-seats)。

## 工作台的執行限制

- **受管 Worktree** 在 Git 變更前，`gitOneShot` 以 `O_NOFOLLOW` 重新開啟並核對目錄身分。介面用 `path_id` 隱藏路徑。清理前檢查 PR，強制移除會回傳 `409 force_disabled`。啟動前若偵測到目錄遭替換，工作台會攔截操作。檢查通過後到 Git 開啟路徑前，同 UID 程序仍有極短的替換時間。`git worktree remove` 會連同工作樹內的 `.gitignore` 檔案一起刪除。Git 也可能刪除被忽略的檔案，因此工作台發現這類檔案時會阻止清理。工作台信任同一 UID 下儲存庫的本機 Git 篩選器設定。
- **本機 Ollama** 以 `/api/ps` 取得已載入模型的 `context_length`。視窗未知或不足時，自動任務停止。模型回應缺少 digest 時也會停止自動派發。輸出預留 `OllamaOutputReserve = 1024 tokens`。輸入預算以 UTF-8 位元組保守估算，與 tokenizer 精確計數可能有差異。
- **一次性本機配對** 使用 `HttpOnly; SameSite=Strict` 工作階段 Cookie，依連接埠命名為 `tongtou_session_<port>`。重新整理後再次配對即可查看及停止執行中的瀏覽器任務，同一執行個體的已驗證工作階段共用此權限。停止仍在執行的串流席位會取消整輪，包括同輪其他席位及後續複核。席位結束後，若要停止整輪，請僅傳入輪次 ID。CSRF 憑證僅存於記憶體。新分頁透過 `MessageChannel` 配對，網址不含 `#token=`。
- **五種程序狀態** 區分有進展、僅心跳、等待訊號、取消中與已取消。macOS、Linux 會等候本機程序群組回收後再確認取消。`reap_confirmed` 僅涵蓋原程序群組（PGID），不含透過 `setsid` 或 `setpgid` 離開該群組的子孫程序。若測試程序清理尚未確認，工作台會保留工作區寫入鎖並持續顯示未確認的原因（API 狀態為 `cleanup_unconfirmed`），直到執行個體重新啟動。

### 協作工具

- **多向通訊與單一席位寫入授權。** Web 與終端機的各席都能用 `tongtou peer --to deputy_a "核對本次差異"` 直接聯絡其他席位。在 Web 工作階段中，持有工作區寫入鎖的本機 CLI 可用 `--delegate-write` 暫借寫入權限給一個指定的本機 CLI，並暫停等候歸還。正式審查（`--converge`）期間禁止借用寫入權限。
- **左側主筆模型熱切換。** 兩輪任務之間可切換至任一支援的模型，無須另開對話。跨供應商切換時，自動交接脈絡簡報與摘要指紋。純對話模型負責規劃與彙整，檔案則由本機 CLI 寫入。
- **自訂串流閘道。** 支援相容於 OpenAI 或 Anthropic 的端點。SSRF 防護會在每次連線時檢查目的位址，鎖定已驗證的 IP 並阻擋重新導向。未經驗證的轉送服務不計為獨立供應商。
- **本機 PR 審查回覆草稿。** 在封條面板預覽並複製已遮蔽敏感資料的 Markdown，核對三席表決、定稿指紋（`sha256_16`）、來源評級與本機實測證據。表決未達共識、測試過期或尚未執行會分別標示。只有測試通過、執行期間程式碼未變，且與目前的 `HEAD` 和 Diff SHA-256 完全相符，才會顯示實測通過。產生草稿全程離線，由你審閱與發布，工具沒有留言或合併權限。

## 快速開始

頁首版本對應本分支的原始碼。請在專案目錄中擇一安裝，並用 `tongtou --version` 確認公開管道實際提供的版本。原始碼也可在 [Gitee 鏡像站](https://gitee.com/tongtou-matrix/tongtou-matrix)查閱。

本版的 `install.sh`、`install-cn.sh` 和 `install.ps1` 預設從 GitHub Releases 下載，依 SHA256SUMS 驗證通過後才解壓縮。npm 可單獨選用。若要從自有可信 HTTPS 鏡像站同時取得安裝包與校驗表，請為 `install-cn.sh` 設定 `TONGTOU_CN_URL`，其餘指令碼使用 `TONGTOU_BASE_URL`。

**macOS / Linux**（Linux 提供完整 Web + `tmux` 三窗格工作台，已於 `x64` 與 `ARM64` 架構驗證）

```bash
curl -fsSL https://tongtoumatrix.com/install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
```

**Windows PowerShell**

```powershell
irm https://tongtoumatrix.com/install.ps1 | iex
```

安裝後可開啟新的 PowerShell 視窗。請先用 `cd` 切換至自己的專案目錄，再啟動工作台。請將下方路徑換成實際專案路徑。

```powershell
Set-Location -LiteralPath 'D:\Projects\MyProject' -ErrorAction Stop
$local = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { Join-Path $HOME 'AppData\Local' }
$bin = Join-Path $local 'Programs\TongtouMatrix\bin\tongtou.exe'
& $bin --version
& $bin demo --json
& $bin web
```

**npm**

```bash
npm i -g tongtou-matrix
```

**npm（npmmirror 鏡像站）**

```bash
npm i -g tongtou-matrix --registry=https://registry.npmmirror.com
```

**macOS / Linux（含 WSL2 Linux 環境）——驗證並啟動完整工作台：**

```bash
tongtou --version && tongtou demo && tongtou web --open
```

在 90 秒內輸入終端顯示的一次性配對碼。在執行中的終端輸入 `pair` 可重新簽發。重新整理頁面需要重新配對。從工作台開啟新分頁可共用目前的工作階段。有效操作成功後會重新計算 30 分鐘的閒置時間，工作階段最長 12 小時。輪詢與心跳不會延長期限。登出時會撤銷所有已配對分頁的工作階段。非互動啟動時以 `--pair-fd N` 指定私有匿名管道寫入端（描述符 ≥3），由父程序讀取一行配對碼。

**桌面版。** 未簽署的 Electron 版本僅供受管理的裝置使用，未提供公開下載。Windows SmartScreen 仍可能顯示警告。

> macOS 和 Linux 支援完整工作台。Windows 原生 CLI 包含 `run` 與 `bus`。Web 配對與對話、本機狀態、Ollama 視窗檢查與五態程序列處於 **Windows Preview** 階段。GitHub Actions（`windows-latest`）在原生 Windows 上驗證 Win32 狀態目錄 ACL、證據封印、跨平台核心函式庫、Ollama 視窗與記憶體偵測（`GlobalMemoryStatusEx`）、Web/Git 允許清單及繼承管道控制代碼 `--pair-fd` 配對，並配合 `GOOS=windows` 下的 `go vet`、`go build`、`go test -c` 檢查。完整的 `-race`、tmux 與受管 Worktree 隔離套件在 macOS 與 Linux 上執行（Windows 建議使用 WSL2）。開啟終端機印出的網址，在 90 秒內輸入配對碼。Windows 的 `--pair-fd` 接收繼承的管道寫入端 HANDLE，只檢查管道類型，父程序須提供私有匿名管道。Windows 證據回復隔離介面會傳回 `ErrUnsupportedPlatformIsolation`。位元組與證據線封印在 Windows 上正常運作。檔案級逐步防重解析點封印校驗在 Windows 上會傳回 `ErrUnsupportedWindowsStepwiseSeal`。受管 Worktree 隔離、強制回收子孫程序群組與 `trio` 多窗格建議使用 **WSL2**。

`tongtou demo` 包含四項離線檢查，無須登入或連線。開啟工作台後，可使用已安裝且受支援的 CLI、API 金鑰或本機 Ollama 選擇陣容，執行任務，再視需要進行跨供應商審查與封存。

[![通透矩陣三窗格工作台](https://tongtoumatrix.com/assets/workbench-zh.png)](https://tongtoumatrix.com/)

[![通透矩陣終端一窗三屏跨廠盲審實錄](https://tongtoumatrix.com/assets/trio-terminal-en.gif)](https://tongtoumatrix.com/?demo=terminal)

<sub>**終端一窗三屏實機實錄（`tongtou trio`）：** 上方原生動態預覽 · 點擊前往官網觀看 1440p 高畫質錄影 [tongtoumatrix.com](https://tongtoumatrix.com/?demo=terminal)（或直連 [MP4](https://tongtoumatrix.com/assets/trio-terminal-en.mp4?v=6)）。</sub>

## 主要功能

- **瀏覽器工作台。** 服務監聽本機回送位址，可設定一位主筆和兩位審查者。簡單問題可交由單一席位回答，也可徵詢其他席位的意見。快速徵詢會標示為**未表決**。
- **跨供應商審查。** 正式審查包含獨立審視、交叉提問與表決，用於交叉核驗關鍵結論。網頁版在首次表決後最多進行三輪修訂與複審。結論會反映實際接受同一份草稿的審查者，審查未齊時會明確標示。
- **終端機工作區。** `tongtou trio` 透過 macOS iTerm2 原生窗格或 macOS/Linux `tmux`（已在 Linux `x64` / `ARM64` 驗證）啟動所選的已安裝 CLI。預設陣容為 AGY、Grok Build 和 Codex。三席皆可替換，也可視需要呼叫第四席 Claude。
- **本機協作與證據。** 透過本機匯流排交換任務和審查意見，使用監控程序觀察工作階段，遮蔽輸入中的敏感資料，並建立和驗證簽署過的證據套件。CLI 與網頁資源隨單一 Go 執行檔發行。
- **合規簡報橋與專案章程。** 支援面向 8 家官方網頁模型的雙向脫敏簡報橋（零網頁自動化、macOS/Linux 支援零呼叫歸檔與純對話席位盲審派發 + 終位元組複核），並支援失敗關閉的純展示 `.tongtou/charter.toml` 自訂。
- **多 Worktree 並行與受控本機測試證據。** 支援本機兄弟目錄多 Worktree 建立、獨立分頁並行切換與受保護清理；支援明確授權執行白名單本機測試，結果與 `(HEAD, Diff SHA-256)` 強綁定並獨立封印，可一鍵關閉全部特權。
- **進度與取消。** 底部程序列顯示距上次有效進展的時間，區分僅有心跳與無訊號。可隨時點選「取消」，本機回收確認後才顯示「已取消」。HTTP 遠端工作可能仍在執行。進度狀態不會觸發核准或變更測試證據。

<details>
<summary><strong>可重現範例：合規簡報橋 4 步深度調研交叉核驗（如 Deep Research 聯動）</strong></summary>

在 macOS / Linux 工作台中，簡報橋以純人工合規流程銜接網頁端長篇調研訂閱與本機跨廠核驗（零瀏覽器自動化、零 Cookie/DOM 擷取、不宣稱未經核實的網頁數量或財務報酬）：

1. **出站脫敏複製（`<= 64 KiB`）**：在簡報橋撰寫調研題面或架構脈絡，本機自動遮蔽金鑰、權杖與個人路徑後複製至剪貼簿（全程 `0` 自動網頁請求）。
2. **手動貼上至目標網頁訂閱**：切換至你本人已登入的 8 家官方網頁模型工作階段（例如在 Gemini 網頁輸入框「工具／更多工具」開啟 **`Deep Research`**），手動按 `⌘V` / `Ctrl+V` 執行深度調研。
3. **入站 `sha256_16` 歸檔（零呼叫草稿歸檔 vs 計費唯讀席初審）**：將回傳長文（`<= 256 KiB`）匯入簡報橋進行入站脫敏、終位元組複核並簽發 `sha256_16` 回執。可選擇**零呼叫草稿／歸檔**（`0` Token 消耗，明確標記為非受信任參考資料載入工作台，絕不當作系統指令執行），或明確發起**計費唯讀席初審**（僅派發給合資格的無工具純對話唯讀席位：雲端 HTTP API、自訂閘道或本機 Ollama）。
4. **本機 CLI 驗證實驗**：於三席工作台交叉核驗關鍵結論（例如檢驗 AI 量化研究中的樣本外假設、前視偏差與交易成本敏感度，或系統架構邊界條件），並經你確認後由本機 CLI 撰寫可重現實驗腳本／單元測試，結合綁定 `(HEAD, Diff SHA-256)` 的實測結果驗收。

</details>

## 預設三席陣容（可替換）

| 終端機席位 | 預設 CLI | 分工 |
| --- | --- | --- |
| 左側 | `agy`（Gemini 4 Neon） | 主筆。拆解工作、協調席位並彙整稿件。 |
| 右上 | `grok`（Grok Build 4.7） | 審查者 A。獨立審查架構與通訊協定邊界。 |
| 右下 | `codex`（GPT-6.3-Astra） | 審查者 B。獨立審查後端行為、並行處理與資安。 |
| 視需要呼叫 | AGY 內建 Claude 或官方 `claude` | 第四席，可協助審查或擬定計畫。 |

- **終端機 CLI 選項**為 AGY、Grok Build、Codex、Claude Code、Gemini CLI、Qwen CLI 和 Kimi CLI。
- **內建 API 與本機預設**包括 DeepSeek、通義千問 Qwen、Kimi、智譜 GLM、MiniMax、豆包 Doubao、OpenAI、xAI Grok、Google Gemini 與本機 Ollama（`127.0.0.1:11434`，無須 API 金鑰）。

執行 `tongtou seats` 可查詢本機 CLI，並列出 API 與本機模型預設。

Ollama 可選模型 · `qwen2.5-coder:14b` / `deepseek-r1:14b` / `llama3.2`

請用 `ollama ps` 查看模型標籤與視窗。缺少 `context_length` 且實體記憶體低於 24 GiB 時，4K 僅作風險提示。單席互動須逐次確認，自動任務不會據此放行。

### 匯流排附件邊界

- 帳本 `payload_expires_at_unix` 未經密碼學簽章。CLI 拒絕 `--ttl 0`，函式庫 TTL 為零時預設 24 小時。
- 「不洩露明文」僅指不會還原過期附件內文。帳本中的原摘要仍可讀，請勿在摘要寫入機密。
- 席位檢查和摘要驗證依賴單一受信任 UID。同一 UID 的寫入者可以同時竄改帳本和分塊。
- 舊版資料列缺少到期欄位或值為零時，GC 後缺塊會拒絕還原，須重送附件。

## 常用指令

| 指令 | 用途 |
| --- | --- |
| `tongtou web --open` | 開啟工作台，預設位址為 `127.0.0.1:17788`（macOS / Linux）。可用 `--locale en` 或 `--locale zh-CN` 設定介面語言。 |
| `tongtou trio [-c] [--autonomous]` | 啟動或繼續三窗格終端機工作區（macOS / Linux）。 |
| `tongtou watch --session SID [--autonomous]` | 監控終端機工作階段。自主處理須明確啟用。 |
| `tongtou bus send / read / wait / seal / status` | 透過本機匯流排交換和封存訊息。 |
| `tongtou peer [--converge] "<任務說明>"` | 在使用中的 Web 工作階段徵詢意見，或用 `--converge` 發起正式審查。在受管終端機席位中，用 `tongtou peer --to deputy_a "<訊息>"` 指定收件席位。 |
| `tongtou blade --diff` | 呼叫第四席審查目前的差異。 |
| `tongtou demo [--json]` | 離線檢查資料遮蔽、跨供應商審查、竄改偵測與證據簽章驗證。 |
| `tongtou update [--check]` | 內建可信公鑰的版本使用 Ed25519 驗證簽章。預設的 `auto` 和 `global` 使用 GitHub Releases，`cn` 提示尚未上線並離線結束。 |

<details>
<summary><strong>三種審查模式與表決結果</strong></summary>

- **單一席位回答**。將小問題或單項修改交給主筆。
- **快速徵詢**。在 Web 工作階段用 `tongtou peer "<任務說明>"` 徵詢其他席位一輪意見，結果會標示為**未表決**。
- **正式審查與封存**。在 Web 工作階段用 `tongtou peer --converge "<任務說明>"` 發起獨立審查、交叉提問與表決。網頁版在首次表決後最多進行三輪修訂與複審。主筆須明確採納稿件，兩位審查者各自表決。三席須核對任務、版本、位元組數、整份檔案直到 EOF 的 SHA-256、前 16 碼及摘要用途，並確認阻斷項為零。缺票或仍有待處理事項時，審查會保持開放。

</details>

<details>
<summary><strong>受控自主模式</strong></summary>

- **預設關閉**。終端機監控程序會觀察程序異常終止、確認提示、上下文壓縮與停滯。
- **受控自主模式（`--autonomous` 或工具列中的自主開關）**。偏好按工作目錄儲存。自 `v0.8.0` 起，螢幕文字**絕不**自動核准任何寫入、指令、測試或連線動作（所有 CLI 確認提示均須手動確認，升級後舊版自動核准偏好將自動降級關閉並顯示一次性遷移提示）。明確啟用僅允許自有空殼程序每席最多重新啟動兩次，並可隨時一鍵關閉全部特權或以 `TONGTOU_DISABLE_PRIVILEGED=1` 立即停用。

</details>

<details>
<summary><strong>開發背景與公開路線圖</strong></summary>

- **開發背景**：以我們實戰打磨數月的多模型跨廠協作方法論親手打造——首個可用版本僅一週成形，並在兩週內歷經多輪跨廠獨立盲審與三平台 CI 實測驗證迭代至 `v1.0.0` 正式上線。採用純 Go 單一執行檔與零建置原生 HTML/CSS/JS 內嵌架構，無須 Node、Python 或其他外部執行環境，本機每一行程式碼皆透明可稽核。
- **公開路線圖**。版本遵循 SemVer 2.0.0。請參閱[路線圖](ROADMAP.md)與 [1.1.1 變更紀錄](CHANGELOG.md)。

</details>

## 授權條款

`FSL-1.1-Apache-2.0` 條款請見 [LICENSE](LICENSE)。品牌使用規範請見[商標政策](TRADEMARK.md)。

<sub>說明：通透矩陣（Tongtou Matrix）為純本機軟體研發協同與跨廠程式碼複核工作台，與廣告投放或數位行銷領域的「通投矩陣」系統無關。</sub>
