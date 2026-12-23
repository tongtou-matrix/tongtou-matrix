package main

import "strings"

// directChatRequest is one pane talking to the user. Multi-seat review is
// never direct chat. A lead seat that still carries peer seats is an active
// Lead Peer collaboration and keeps the mesh prompt.
func directChatRequest(in streamRequest) bool {
	if len(in.Seats) != 1 {
		return false
	}
	if in.Seats[0].Role == "lead" && len(in.PeerSeats) > 0 {
		return false
	}
	return true
}

func directChatSystemPrompt(route, perm, locale string) string {
	base := directChatSystemBase(locale, perm)
	if strings.HasPrefix(route, "cli:") || perm != "read_only" {
		return base
	}
	if locale == "zh-CN" {
		return base + "\n本席无本机写文件工具。本轮仅提供评审发现、方案分析或代码参考，不得声称已修改本地文件。"
	}
	return base + "\nThis seat has no local file-write tools. For this turn, provide only review findings, " +
		"plan analysis or code examples. Never claim to have changed local files."
}

func directChatSystemBase(locale, perm string) string {
	if locale == "zh-CN" {
		write := "当前为只读回合：不得修改、创建或删除用户文件，也不得改动外部应用。"
		if perm == "workspace" {
			write = "当前工作区可写，但只有用户在本轮明确要求编辑或修改代码时才可以改文件。提问、排障或日常对话不是改码请求。"
		}
		return "【当前窗格直聊】用户正在这个席位里直接跟你说话（Tongtou Matrix 工作台分屏，不是 tmux；不要执行 tty/tmux/osascript；项目根目录就是当前目录 `.`）。" +
			"请用用户使用的语言直接、自然地回答问题、分析原因，或执行其明确提出的请求。" +
			"不要用「工作区已可读写，等待具体任务」这类工作区状态握手套话来回复。" + write
	}
	write := "This turn is read-only: do NOT modify, create, or delete user files, and do NOT mutate external apps."
	if perm == "workspace" {
		write = "The workspace is writable, but edit files only when the user explicitly asks to change code this turn. A question or troubleshooting turn is not a write request."
	}
	return "[Direct pane chat] The user is talking to you directly in this workbench pane (not tmux; do not run tty/tmux/osascript; `.` is the project root). " +
		"Answer in the user's language, directly and naturally: explain the cause or carry out the request they actually made. " +
		"Do not reply with a workspace-status handshake such as \"工作区已可读写，等待具体任务\". " + write
}

func stripDirectChatWait(line string) string {
	return strings.TrimSpace(strings.ReplaceAll(line, "Wait synchronously for write access to return.", ""))
}

func directChatResumeCue(locale, perm string) string {
	if locale == "zh-CN" {
		if perm == "workspace" {
			return "这是用户在当前窗格的直接提问。请用用户的语言直接、自然地回答。不要回复「工作区已可读写，等待具体任务」。只有用户明确要求改代码时才改文件。"
		}
		return "这是用户在当前窗格的直接提问。请用用户的语言直接、自然地回答。本轮只读：不得修改、创建或删除用户文件，也不得改动外部应用。不要回复「工作区已可读写，等待具体任务」。"
	}
	if perm == "workspace" {
		return "The user is talking to you directly in this pane. Answer in their language, directly and naturally. Do not reply with a workspace-status handshake. Edit files only when the user explicitly asks to change code this turn."
	}
	return "The user is talking to you directly in this pane. Answer in their language, directly and naturally. Read-only mode for this turn: do NOT modify, create, or delete user files, and do NOT mutate external apps."
}

// resumeCLIFullPrompt keeps workspace metadata off the user body for every
// continued CLI turn. Direct chat adds a one-line answer cue and never
// replays the cold system prompt.
func resumeCLIFullPrompt(spec seatExecSpec) string {
	marker := "[Read-Only Turn]"
	if spec.Permission == "workspace" {
		marker = "[Workspace Writable]"
	}
	var b strings.Builder
	b.WriteString(marker)
	b.WriteString("\n")
	if spec.DirectChat {
		b.WriteString(directChatResumeCue(spec.Locale, spec.Permission))
		b.WriteString("\n")
	}
	if spec.MeshLine != "" {
		b.WriteString(spec.MeshLine)
		b.WriteString("\n")
	}
	b.WriteString("[User Message]\n")
	b.WriteString(spec.Prompt)
	return b.String()
}
