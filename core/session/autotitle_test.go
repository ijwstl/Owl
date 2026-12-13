package session

import "testing"

func TestSanitizeAndFallbackTitle(t *testing.T) {
	if got := sanitizeGeneratedTitle("  \"《排查工作区记忆更新报错》\"。\n第二行说明"); got != "排查工作区记忆更新报错" {
		t.Fatalf("sanitizeGeneratedTitle = %q, want %q", got, "排查工作区记忆更新报错")
	}

	if got := fallbackTitleFromPrompt("[Attached File: /Users/test/main.go]\n\n帮我解释一下这个文件的路由结构"); got != "帮我解释一下这个文件的路由结构" {
		t.Fatalf("fallbackTitleFromPrompt = %q, want clean user prompt line", got)
	}

	if !isDefaultSessionTitle("新对话") || !isDefaultSessionTitle("New Conversation") || !isDefaultSessionTitle("") {
		t.Fatalf("expected default titles to match")
	}
	if isDefaultSessionTitle("重构登录模块") {
		t.Fatalf("custom title should not match default title")
	}
}
