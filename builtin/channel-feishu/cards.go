package channelfeishu

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/core/channel"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	approvalActionType      = "owl_tool_approval"
	commandActionType       = "owl_command"
	feishuStreamElementID   = "owl_stream_md"
	feishuReasoningElemID   = "owl_reasoning_md"
	maxFeishuCardTextLength = 2200
)

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

func formatApprovalBody(req sdk.ApprovalRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Tool:** `%s`\n", req.ToolName)
	fmt.Fprintf(&b, "**Risk:** `%s`\n", req.RiskLevel)
	fmt.Fprintf(&b, "**Approval ID:** `%s`\n", req.ID)

	if len(req.Summary) > 0 {
		var m map[string]any
		if err := json.Unmarshal(req.Summary, &m); err == nil {
			if cmd, ok := m["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				fmt.Fprintf(&b, "\n```bash\n%s\n```", truncateRunes(strings.TrimSpace(cmd), 1000))
			} else if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
				fmt.Fprintf(&b, "**Path:** `%s`\n", strings.TrimSpace(p))
				if diff, ok := m["diff"].(string); ok && strings.TrimSpace(diff) != "" {
					fmt.Fprintf(&b, "\n```diff\n%s\n```", truncateRunes(strings.TrimSpace(diff), 1000))
				}
			} else {
				pretty, _ := json.MarshalIndent(m, "", "  ")
				fmt.Fprintf(&b, "\n```json\n%s\n```", truncateRunes(string(pretty), 1000))
			}
		} else {
			fmt.Fprintf(&b, "\n%s", truncateRunes(strings.TrimSpace(string(req.Summary)), 1000))
		}
	}
	return truncateRunes(b.String(), maxFeishuCardTextLength)
}

func severityHeaderTemplate(risk sdk.RiskLevel) string {
	switch risk {
	case sdk.RiskL3Always:
		return "red"
	case sdk.RiskL1Auto:
		return "blue"
	default:
		return "orange"
	}
}

// buildApprovalCardJSON builds a Feishu Interactive Card for HITL tool approval.
func buildApprovalCardJSON(req sdk.ApprovalRequest) string {
	body := formatApprovalBody(req)
	baseVal := map[string]any{
		"type":             approvalActionType,
		"approval_id":      req.ID,
		"tool_name":        req.ToolName,
		"external_chat_id": req.ExternalChatID,
		"body":             truncateRunes(body, 1400),
	}

	approveVal := cloneAnyMap(baseVal)
	approveVal["action"] = "approve"

	denyVal := cloneAnyMap(baseVal)
	denyVal["action"] = "reject"

	actions := []map[string]any{
		{
			"tag":  "button",
			"text": map[string]any{"tag": "plain_text", "content": "✅ Approve"},
			"type": "primary",
			"value": approveVal,
		},
	}
	if req.RiskLevel == sdk.RiskL2Session {
		sessionVal := cloneAnyMap(baseVal)
		sessionVal["action"] = "approve_session"
		actions = append(actions, map[string]any{
			"tag":   "button",
			"text":  map[string]any{"tag": "plain_text", "content": "✅ Allow Session"},
			"type":  "default",
			"value": sessionVal,
		})
	}
	actions = append(actions, map[string]any{
		"tag":   "button",
		"text":  map[string]any{"tag": "plain_text", "content": "❌ Reject"},
		"type":  "danger",
		"value": denyVal,
	})

	card := map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": severityHeaderTemplate(req.RiskLevel),
			"title": map[string]any{
				"tag":     "plain_text",
				"content": "🛡️ Owl Tool Approval Required",
			},
		},
		"elements": []any{
			map[string]any{"tag": "markdown", "content": body},
			map[string]any{"tag": "hr"},
			map[string]any{
				"tag":     "markdown",
				"content": fmt.Sprintf("Text fallback: `/approve %s` or `/reject %s`", shortPrefix(req.ID, 10), shortPrefix(req.ID, 10)),
			},
			map[string]any{
				"tag":     "action",
				"actions": actions,
			},
		},
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

// buildResolvedApprovalCardJSON builds the updated card shown after approval/rejection from desktop or Feishu.
func buildResolvedApprovalCardJSON(req sdk.ApprovalRequest, res sdk.ApprovalResolution, bodySnapshot string) string {
	title := "⌛ Cancelled"
	template := "grey"
	statusLine := fmt.Sprintf("Approval for `%s` was cancelled.", req.ToolName)

	actor := strings.TrimSpace(res.OperatorChannel)
	if strings.TrimSpace(res.OperatorID) != "" {
		actor = fmt.Sprintf("%s (%s)", actor, strings.TrimSpace(res.OperatorID))
	}
	by := ""
	if actor != "" {
		by = fmt.Sprintf(" via `%s`", actor)
	}

	switch res.Status {
	case sdk.ApprovalApproved:
		title = "✅ Approved"
		template = "green"
		if res.AllowSession {
			statusLine = fmt.Sprintf("Tool `%s` approved%s (session grant enabled).", req.ToolName, by)
		} else {
			statusLine = fmt.Sprintf("Tool `%s` approved%s.", req.ToolName, by)
		}
	case sdk.ApprovalRejected:
		title = "❌ Rejected"
		template = "red"
		if reason := strings.TrimSpace(res.RejectReason); reason != "" {
			statusLine = fmt.Sprintf("Tool `%s` rejected%s: %s", req.ToolName, by, reason)
		} else {
			statusLine = fmt.Sprintf("Tool `%s` rejected%s.", req.ToolName, by)
		}
	}

	elements := make([]any, 0, 3)
	if strings.TrimSpace(bodySnapshot) != "" {
		elements = append(elements, map[string]any{"tag": "markdown", "content": truncateRunes(bodySnapshot, 1600)})
		elements = append(elements, map[string]any{"tag": "hr"})
	}
	elements = append(elements, map[string]any{"tag": "markdown", "content": statusLine})

	card := map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": template,
			"title": map[string]any{
				"tag":     "plain_text",
				"content": title,
			},
		},
		"elements": elements,
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

// buildMarkdownCardJSON builds a clean Feishu Card JSON 2.0 markdown message for assistant responses.
func buildMarkdownCardJSON(markdown string) string {
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{"wide_screen_mode": true},
		"body": map[string]any{
			"elements": []any{
				map[string]any{
					"tag":     "markdown",
					"content": markdown,
				},
			},
		},
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

// buildStreamingCardJSON builds a Feishu CardKit 2.0 streaming card payload.
func buildStreamingCardJSON(initialText string) string {
	if strings.TrimSpace(initialText) == "" {
		initialText = "⏳ ..."
	}
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"streaming_mode":   true,
			"wide_screen_mode": true,
		},
		"body": map[string]any{
			"elements": []any{
				map[string]any{
					"tag":        "markdown",
					"element_id": feishuStreamElementID,
					"content":    initialText,
				},
			},
		},
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

// buildCommandCardJSON builds a Feishu Interactive Card with click-to-run slash command buttons
// (used for /sessions and /workspaces interactive switching).
func buildCommandCardJSON(markdownContent string, buttonRows [][]channel.CommandButton, externalChatID string) string {
	elements := []any{
		map[string]any{"tag": "markdown", "content": truncateRunes(markdownContent, maxOutboundCardRunes)},
		map[string]any{"tag": "hr"},
	}

	for _, row := range buttonRows {
		if len(row) == 0 {
			continue
		}
		actions := make([]map[string]any, 0, len(row))
		for _, btn := range row {
			if strings.TrimSpace(btn.Label) == "" || strings.TrimSpace(btn.Command) == "" {
				continue
			}
			btnType := "default"
			if btn.Style == "primary" {
				btnType = "primary"
			}
			actions = append(actions, map[string]any{
				"tag":  "button",
				"text": map[string]any{"tag": "plain_text", "content": btn.Label},
				"type": btnType,
				"value": map[string]any{
					"type":             commandActionType,
					"command":          btn.Command,
					"external_chat_id": externalChatID,
				},
			})
		}
		if len(actions) > 0 {
			elements = append(elements, map[string]any{
				"tag":     "action",
				"actions": actions,
			})
		}
	}

	card := map[string]any{
		"config": map[string]any{
			"wide_screen_mode": true,
		},
		"elements": elements,
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func shortPrefix(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
