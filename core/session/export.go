package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const exportJSONLSchemaVersion = 1

type exportSessionMeta struct {
	Type          string         `json:"type"`
	SchemaVersion int            `json:"schema_version"`
	ExportedAt    int64          `json:"exported_at"`
	Session       *sdk.Session   `json:"session"`
	Workspace     *sdk.Workspace `json:"workspace,omitempty"`
}

// ExportJSONL writes a standard JSONL export of the session's active event branch to w.
// Line 1 is a compact session_meta header containing schema_version, exported_at, session,
// and optional workspace metadata; subsequent lines contain one compact JSON object per
// active-branch sdk.SessionEvent.
func (s *Store) ExportJSONL(ctx context.Context, sessionID string, w io.Writer) error {
	if w == nil {
		return errors.New("session: export writer must not be nil")
	}
	sess, ws, events, err := s.loadExportSnapshot(ctx, sessionID)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	meta := exportSessionMeta{
		Type:          "session_meta",
		SchemaVersion: exportJSONLSchemaVersion,
		ExportedAt:    time.Now().UnixMilli(),
		Session:       sess,
		Workspace:     ws,
	}
	if err := enc.Encode(meta); err != nil {
		return fmt.Errorf("session: encode jsonl meta: %w", err)
	}

	for _, ev := range events {
		ev.Payload = normalizeRawJSON(ev.Payload)
		if err := enc.Encode(ev); err != nil {
			return fmt.Errorf("session: encode jsonl event seq=%d: %w", ev.Seq, err)
		}
	}
	return nil
}

// ExportMarkdown writes a human-readable Markdown transcript of the session's active branch to w,
// including session metadata, bound workspace paths, user/assistant turns, collapsible <details>
// sections for reasoning/tool calls/tool results, and approval/job callback summaries.
func (s *Store) ExportMarkdown(ctx context.Context, sessionID string, w io.Writer) error {
	if w == nil {
		return errors.New("session: export writer must not be nil")
	}
	sess, ws, events, err := s.loadExportSnapshot(ctx, sessionID)
	if err != nil {
		return err
	}

	var b strings.Builder
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = DefaultSessionTitle
	}
	fmt.Fprintf(&b, "# %s\n\n", title)

	// Session metadata header.
	fmt.Fprintf(&b, "- **Session ID**: `%s`\n", sess.ID)
	fmt.Fprintf(&b, "- **Mode**: `%s`\n", sess.Mode)
	fmt.Fprintf(&b, "- **Status**: `%s`\n", sess.Status)
	if sess.Incognito {
		b.WriteString("- **Incognito**: `true`\n")
	}
	if sess.SubagentRole != "" {
		fmt.Fprintf(&b, "- **Subagent Role**: `%s`\n", sess.SubagentRole)
	}
	if sess.ParentSessionID != "" {
		fmt.Fprintf(&b, "- **Parent Session**: `%s`\n", sess.ParentSessionID)
	}
	if sess.ModelOverride != "" {
		fmt.Fprintf(&b, "- **Model Override**: `%s`\n", sess.ModelOverride)
	}
	fmt.Fprintf(&b, "- **Created At**: %s\n", formatUnixMilli(sess.CreatedAt))
	fmt.Fprintf(&b, "- **Updated At**: %s\n", formatUnixMilli(sess.UpdatedAt))

	if ws != nil {
		fmt.Fprintf(&b, "- **Workspace**: %s (`%s`)\n", ws.Name, ws.ID)
		if len(ws.Paths) > 0 {
			b.WriteString("- **Workspace Paths**:\n")
			for _, wp := range ws.Paths {
				if wp.Readonly {
					fmt.Fprintf(&b, "  - `%s` (readonly)\n", wp.Path)
				} else {
					fmt.Fprintf(&b, "  - `%s`\n", wp.Path)
				}
			}
		}
	}

	b.WriteString("\n---\n\n")

	// Pre-scan explicit EventToolCall IDs so assistant_message tool_calls are not duplicated
	// when separate tool_call events are also present in the stream.
	explicitToolCallIDs := make(map[string]struct{})
	for _, ev := range events {
		if ev.EventType != sdk.EventToolCall {
			continue
		}
		var p ToolCallPayload
		if err := json.Unmarshal(ev.Payload, &p); err == nil && p.ToolCallID != "" {
			explicitToolCallIDs[p.ToolCallID] = struct{}{}
		}
	}

	for _, ev := range events {
		ts := formatUnixMilli(ev.CreatedAt)
		switch ev.EventType {
		case sdk.EventUserMessage:
			var p UserMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			fmt.Fprintf(&b, "## User (%s · `%s`)\n\n", ts, ev.SourceChannel)
			b.WriteString(p.Content)
			b.WriteString("\n\n")

		case sdk.EventContextCompacted:
			if p, ok := parseContextCompactedEvent(ev); ok {
				fmt.Fprintf(&b, "---\n\n### Context Compacted (%s · %d → %d est. tokens)\n\n", ts, p.EstimatedBeforeTokens, p.EstimatedAfterTokens)
				b.WriteString(p.Summary)
				b.WriteString("\n\n---\n\n")
			}

		case sdk.EventAssistantMessage:
			var p AssistantMessagePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			header := fmt.Sprintf("## Assistant (%s", ts)
			if p.Model != "" {
				header += fmt.Sprintf(" · `%s`", p.Model)
			}
			header += ")\n\n"
			b.WriteString(header)

			if strings.TrimSpace(p.Reasoning) != "" {
				b.WriteString("<details>\n<summary>Reasoning</summary>\n\n")
				b.WriteString(p.Reasoning)
				b.WriteString("\n\n</details>\n\n")
			}
			if strings.TrimSpace(p.Content) != "" {
				b.WriteString(p.Content)
				b.WriteString("\n\n")
			}
			for _, tc := range p.ToolCalls {
				if tc.ID != "" {
					if _, hasExplicit := explicitToolCallIDs[tc.ID]; hasExplicit {
						continue
					}
				}
				writeToolCallDetails(&b, tc.ID, tc.Name, tc.Arguments)
			}

		case sdk.EventToolCall:
			var p ToolCallPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			writeToolCallDetails(&b, p.ToolCallID, p.ToolName, p.Arguments)

		case sdk.EventToolResult:
			var p ToolResultPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			badge := "ok"
			if p.IsError {
				badge = "error"
			}
			fmt.Fprintf(&b, "<details>\n<summary>Tool Result: <code>%s</code> (<code>%s</code>) [%s]</summary>\n\n", p.ToolName, p.ToolCallID, badge)
			if p.JobID != "" {
				fmt.Fprintf(&b, "- **Background Job ID**: `%s`\n\n", p.JobID)
			}
			writeFencedBlock(&b, "text", p.Content)
			b.WriteString("</details>\n\n")

		case sdk.EventApprovalRequested:
			var p ApprovalEventPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			fmt.Fprintf(&b, "> **Approval Requested** (`%s`) — Tool: `%s` · Risk: `%s` · Status: `%s` (%s)\n\n",
				p.ApprovalID, p.ToolName, p.RiskLevel, p.Status, ts)
			if len(bytes.TrimSpace(p.Summary)) > 0 && string(bytes.TrimSpace(p.Summary)) != "{}" {
				fmt.Fprintf(&b, "<details>\n<summary>Approval Summary (<code>%s</code>)</summary>\n\n", p.ToolName)
				writeFencedBlock(&b, "json", prettyJSON(p.Summary))
				b.WriteString("</details>\n\n")
			}

		case sdk.EventApprovalResolved:
			var p ApprovalEventPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			fmt.Fprintf(&b, "> **Approval Resolved** (`%s`) — Tool: `%s` · Decision: `%s`", p.ApprovalID, p.ToolName, p.Status)
			if p.OperatorChannel != "" {
				fmt.Fprintf(&b, " · Channel: `%s`", p.OperatorChannel)
			}
			if p.OperatorID != "" {
				fmt.Fprintf(&b, " · Operator: `%s`", p.OperatorID)
			}
			if p.AllowSession {
				b.WriteString(" · `allow_session=true`")
			}
			if strings.TrimSpace(p.RejectReason) != "" {
				fmt.Fprintf(&b, " · Reason: %s", strings.TrimSpace(p.RejectReason))
			}
			fmt.Fprintf(&b, " (%s)\n\n", ts)

		case sdk.EventJobCallback:
			var p JobCallbackPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			fmt.Fprintf(&b, "> **Background Job Callback** (`%s`) — Type: `%s` · Status: `%s`", p.JobID, p.JobType, p.Status)
			if p.ExitCode != nil {
				fmt.Fprintf(&b, " · Exit Code: `%d`", *p.ExitCode)
			}
			if p.DurationMs > 0 {
				fmt.Fprintf(&b, " · Duration: `%dms`", p.DurationMs)
			}
			fmt.Fprintf(&b, " (%s)\n\n", ts)
			if p.Description != "" || strings.TrimSpace(p.ResultSummary) != "" || p.LogPath != "" {
				fmt.Fprintf(&b, "<details>\n<summary>Job Details (<code>%s</code>)</summary>\n\n", p.JobID)
				if p.Description != "" {
					fmt.Fprintf(&b, "- **Description**: `%s`\n", p.Description)
				}
				if p.LogPath != "" {
					fmt.Fprintf(&b, "- **Log Path**: `%s`\n", p.LogPath)
				}
				if strings.TrimSpace(p.ResultSummary) != "" {
					b.WriteString("\n")
					writeFencedBlock(&b, "text", p.ResultSummary)
				}
				b.WriteString("</details>\n\n")
			}

		case sdk.EventModeUpgraded:
			var p ModeUpgradedPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			fmt.Fprintf(&b, "---\n\n> **Mode Upgraded**: `%s` → `%s` · Workspace: **%s** (`%s`) (%s)\n\n",
				p.FromMode, p.ToMode, p.WorkspaceName, p.WorkspaceID, ts)
			if len(p.Paths) > 0 {
				for _, path := range p.Paths {
					fmt.Fprintf(&b, "- `%s`\n", path)
				}
				b.WriteString("\n")
			}

		case sdk.EventSubagentSpawned, sdk.EventSubagentCompleted:
			fmt.Fprintf(&b, "<details>\n<summary>%s (%s)</summary>\n\n", ev.EventType, ts)
			writeFencedBlock(&b, "json", prettyJSON(ev.Payload))
			b.WriteString("</details>\n\n")

		case sdk.EventSystemNotice:
			if cp, ok := parseContextCompactedEvent(ev); ok {
				fmt.Fprintf(&b, "---\n\n### Context Compacted (%s · %d → %d est. tokens)\n\n", ts, cp.EstimatedBeforeTokens, cp.EstimatedAfterTokens)
				b.WriteString(cp.Summary)
				b.WriteString("\n\n---\n\n")
				continue
			}
			var p SystemNoticePayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				continue
			}
			level := strings.ToUpper(strings.TrimSpace(p.Level))
			if level == "" {
				level = "INFO"
			}
			fmt.Fprintf(&b, "> **[System Notice · %s]** %s (%s)\n\n", level, p.Message, ts)
		}
	}

	_, err = io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("session: write markdown export: %w", err)
	}
	return nil
}

func (s *Store) loadExportSnapshot(ctx context.Context, sessionID string) (*sdk.Session, *sdk.Workspace, []sdk.SessionEvent, error) {
	sess, err := s.GetSession(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, err
	}

	var ws *sdk.Workspace
	if sess.WorkspaceID != "" {
		loaded, wsErr := s.loadWorkspace(ctx, sess.WorkspaceID)
		if wsErr == nil {
			ws = loaded
		} else if !errors.Is(wsErr, sdk.ErrNotFound) {
			return nil, nil, nil, wsErr
		}
	}

	events, err := s.ListActiveBranchEvents(ctx, sess.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	return sess, ws, events, nil
}

func writeToolCallDetails(b *strings.Builder, id, name string, args json.RawMessage) {
	fmt.Fprintf(b, "<details>\n<summary>Tool Call: <code>%s</code> (<code>%s</code>)</summary>\n\n", name, id)
	writeFencedBlock(b, "json", prettyJSON(args))
	b.WriteString("</details>\n\n")
}

func writeFencedBlock(b *strings.Builder, lang, content string) {
	fence := "```"
	for strings.Contains(content, fence) {
		fence += "`"
	}
	fmt.Fprintf(b, "%s%s\n%s", fence, lang, content)
	if !strings.HasSuffix(content, "\n") {
		b.WriteString("\n")
	}
	fmt.Fprintf(b, "%s\n\n", fence)
}

func prettyJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "{}"
	}
	var out bytes.Buffer
	if err := json.Indent(&out, trimmed, "", "  "); err != nil {
		return string(trimmed)
	}
	return out.String()
}

func formatUnixMilli(ms int64) string {
	if ms <= 0 {
		return "unknown"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}
