package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var numberedStepRe = regexp.MustCompile(`^(?:Step\s*\d+|第\s*\d+\s*[步刀]|\d+[\.\)、])\s*[:：\-]?\s*(.+)$`)

func parseDecomposedSteps(raw, fallbackPrompt string) []taskStepItem {
	var items []taskStepItem
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*• "))
		if m := numberedStepRe.FindStringSubmatch(t); len(m) == 2 {
			body := strings.TrimSpace(m[1])
			if body == "" {
				continue
			}
			title := body
			obj := body
			if parts := strings.SplitN(body, "—", 2); len(parts) == 2 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			} else if parts := strings.SplitN(body, "：", 2); len(parts) == 2 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			} else if parts := strings.SplitN(body, ":", 2); len(parts) == 2 && len(parts[0]) < 48 {
				title, obj = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			}
			items = append(items, taskStepItem{
				Index:     len(items) + 1,
				Title:     truncateUTF8(strings.Trim(title, "*` "), 56),
				Objective: truncateUTF8(obj, 260),
				Status:    "pending",
			})
			if len(items) >= 6 {
				break
			}
		}
	}
	if len(items) < 2 {
		base := truncateUTF8(strings.TrimSpace(fallbackPrompt), 120)
		items = []taskStepItem{
			{Index: 1, Title: "架构边界与接口契约摸底", Objective: "摸清涉及模块、数据结构与安全边界：" + base, Status: "pending"},
			{Index: 2, Title: "核心功能实现与跨厂互审", Objective: "落盘核心代码逻辑并由双审席核查边界漏洞：" + base, Status: "pending"},
			{Index: 3, Title: "回归验真与防篡改封存收口", Objective: "执行单测回归、全席 ACCEPT 表决并封存证据包：" + base, Status: "pending"},
		}
	}
	items[0].Status = "active"
	return items
}

func (a *webApp) serveCloseStep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID     string `json:"thread_id"`
		ForceCompact bool   `json:"force_compact,omitempty"`
	}
	if !readJSON(w, r, &in) || in.ThreadID == "" {
		http.Error(w, "thread_id required", 400)
		return
	}
	lc, err := a.studio.tryCloseSliceGovernance(in.ThreadID, "", "", in.ForceCompact)
	if err != nil {
		if errors.Is(err, errTargetNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, "failed to persist slice closure: "+redact.RedactCrashText(err.Error()), http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "thread_id": in.ThreadID, "lifecycle": lc})
}

func (a *webApp) serveDecompose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ThreadID string `json:"thread_id,omitempty"`
		Prompt   string `json:"prompt"`
		Route    string `json:"route"`
		Model    string `json:"model,omitempty"`
		Effort   string `json:"effort,omitempty"`
		Worktree string `json:"worktree,omitempty"`
		Locale   string `json:"locale,omitempty"`
	}
	if !readJSON(w, r, &in) || strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "prompt required", 400)
		return
	}
	workDir, wCode, wErr := a.studio.resolveRequestWorktree(in.Worktree, in.ThreadID, false)
	if wErr != nil {
		http.Error(w, wErr.Error(), wCode)
		return
	}
	cleanPrompt := redact.RedactCrashText(strings.TrimSpace(in.Prompt))
	route := in.Route
	if route == "" {
		route = "sim:offline"
	}
	var rawBuf strings.Builder
	if route != "sim:offline" {
		sys := "Decompose the user's large engineering goal into 3 to 5 high-cohesion, independently verifiable sequential steps."
		ask := "请将以下大任务拆解为 3 到 5 个按序推进、高内聚低耦合、每步可独立验收收口的子步骤。严格每行输出一条，格式为 `1. 步骤短标题：本步具体交付物与验收标准`（不要输出多余寒暄）：\n\n" + cleanPrompt
		if in.Locale == "en" {
			ask = "Break the following large task into 3 to 5 sequential, independently verifiable steps. Output strictly one numbered line per step as `1. Short Title: Concrete deliverable & verification criteria`:\n\n" + cleanPrompt
		}
		ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
		_ = a.execSeatStream(ctx, seatExecSpec{
			Role: "lead", Route: route, Model: in.Model, Effort: "low",
			System: sys, Prompt: ask, Permission: "read_only",
			WorkDir: workDir, Locale: in.Locale,
		}, func(chunk string, reasoning bool) {
			if !reasoning && rawBuf.Len() < 8192 {
				rawBuf.WriteString(chunk)
			}
		})
		cancel()
	}
	steps := parseDecomposedSteps(rawBuf.String(), cleanPrompt)
	th, lc, saveErr := a.studio.tryInitThreadSteps(in.ThreadID, workDir, cleanPrompt, steps)
	if saveErr != nil {
		http.Error(w, "failed to persist decomposed steps: "+redact.RedactCrashText(saveErr.Error()), http.StatusInternalServerError)
		return
	}
	jsonReply(w, map[string]any{"ok": true, "thread_id": th.ID, "thread_title": th.Title, "steps": steps, "lifecycle": lc})
}
