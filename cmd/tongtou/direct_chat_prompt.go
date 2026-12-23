package main

import "strings"

// singleSeatDirectChat is one pane talking to the user. Multi-seat review is
// never direct chat. A lead seat is direct chat unless this route can dispatch
// on the filtered bridge. A fixed chat-only custom gateway cannot. A CLI lead
// can dispatch only with the write lock and workspace permission.
func singleSeatDirectChat(in streamRequest, b *peerBridgeSession, route, perm string) bool {
	if len(in.Seats) != 1 {
		return false
	}
	if in.Seats[0].Role != "lead" {
		return true
	}
	if b == nil || b.callerRole != "lead" || len(b.peerSeats) == 0 {
		return true
	}
	if strings.HasPrefix(route, "cli:") {
		return !(b.callerOwnsWriteLock && perm == "workspace")
	}
	return !nonCLILeadCanDispatch(b, route)
}

func nonCLILeadCanDispatch(b *peerBridgeSession, route string) bool {
	if strings.HasPrefix(route, "api:") || strings.HasPrefix(route, "sub:") || strings.HasPrefix(route, "local:") {
		return true
	}
	if b == nil || b.app == nil || b.app.studio == nil || !strings.HasPrefix(route, "custom:") {
		return false
	}
	g, _, ok := b.app.studio.customGateway(route)
	return ok && g.Protocol == gatewayOpenAI
}

// bridgeEffectivePermission applies the CLI downgrade augmentLeadSpec applies
// once a bridge exists, so the system text matches this turn's permission.
func bridgeEffectivePermission(b *peerBridgeSession, route, role, perm string) string {
	if b == nil || role != b.callerRole || !strings.HasPrefix(route, "cli:") {
		return perm
	}
	if !b.callerOwnsWriteLock || perm != "workspace" {
		return "read_only"
	}
	return perm
}

func directChatSystemPrompt(route, perm, locale string) string {
	base := directChatSystemBase(locale, perm)
	if strings.HasPrefix(route, "cli:") || perm != "read_only" {
		return base
	}
	if locale == "zh-CN" {
		return base + "\n本席无本机写文件工具。不得修改本地文件，也不得声称已落盘。"
	}
	return base + "\nThis seat has no local file-write tools. Do not modify local files or claim to have changed them."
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

// cliPeerMeshLine appends the write-lock wait sentence only for collaboration.
// The quoted binary is never scanned, so a path that contains the same words
// stays byte-for-byte.
func cliPeerMeshLine(prefix, quotedBin string, direct bool) string {
	line := prefix + quotedBin + " peer [--to <role|all>] [--delegate-write] [--converge] \"<neutral brief>\". " +
		"Default read-only. --delegate-write requires one explicit local CLI --to <lead|deputy_a|deputy_b|blade>, never --converge."
	if !direct {
		line += " Wait synchronously for write access to return."
	}
	return line
}

func directChatResumeCue(locale, perm string) string {
	if locale == "zh-CN" {
		if perm == "workspace" {
			return "这是用户在当前窗格的直接提问。请用用户的语言直接、自然地回答。不要回复「工作区已可读写，等待具体任务」。只有用户在本轮明确要求改代码时才改文件。"
		}
		return "这是用户在当前窗格的直接提问。请用用户的语言直接、自然地回答。本轮只读：不得修改、创建或删除用户文件，也不得改动外部应用。不要回复「工作区已可读写，等待具体任务」。"
	}
	if perm == "workspace" {
		return "The user is talking to you directly in this pane. Answer in their language, directly and naturally. Do not reply with a workspace-status handshake. Edit files only when the user explicitly asks to change code this turn."
	}
	return "The user is talking to you directly in this pane. Answer in their language, directly and naturally. Read-only mode for this turn: do NOT modify, create, or delete user files, and do NOT mutate external apps. Do not reply with a workspace-status handshake such as \"工作区已可读写，等待具体任务\"."
}

// resumeCLIFullPrompt keeps workspace metadata off the user body for every
// continued CLI turn. Direct chat adds a one-line answer cue. A collaboration
// resume replays that role's rules until one non-direct turn of the current
// generation completes. Later same-mode resumes do not replay System.
func resumeCLIFullPrompt(spec seatExecSpec) string {
	marker := "[Read-Only Turn]"
	if spec.Permission == "workspace" {
		marker = "[Workspace Writable]"
	}
	var b strings.Builder
	b.WriteString(marker)
	b.WriteString("\n")
	if spec.replayRules && !spec.DirectChat {
		b.WriteString("[Role]\n")
		b.WriteString(roleSystemPrompt(spec.Role, "trio", spec.Locale))
		b.WriteString("\n")
	}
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
