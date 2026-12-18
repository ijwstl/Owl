package channel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/owl-agent/owl/core/approval"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultSessionsLimit = 10
	maxSessionsLimit     = 100
	shortIDLength        = 18
)

// CommandResult describes the outcome of routing an inbound channel message through CommandRouter.
type CommandResult struct {
	Handled       bool   `json:"handled"`
	ReplyText     string `json:"reply_text,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	ExportFormat  string `json:"export_format,omitempty"`
	ExportContent string `json:"export_content,omitempty"`
}

// CommandRouterDeps bundles collaborators used by built-in slash commands.
type CommandRouterDeps struct {
	Bindings    *BindingStore
	Scheduler   *session.Scheduler
	Store       *session.Store
	WsMgr       *workspace.Manager
	ApprovalMgr *approval.Manager
	JobMgr      *jobs.Manager
	CfgMgr      *config.Manager
}

// CommandRouter parses and executes Owl's built-in slash commands consistently across
// Desktop UI and all connected IM channels.
type CommandRouter struct {
	bindings    *BindingStore
	scheduler   *session.Scheduler
	store       *session.Store
	wsMgr       *workspace.Manager
	approvalMgr *approval.Manager
	jobMgr      *jobs.Manager
	cfgMgr      *config.Manager
}

// NewCommandRouter constructs a CommandRouter from the supplied dependencies.
func NewCommandRouter(deps CommandRouterDeps) *CommandRouter {
	store := deps.Store
	if store == nil && deps.Scheduler != nil {
		store = deps.Scheduler.Store()
	}
	return &CommandRouter{
		bindings:    deps.Bindings,
		scheduler:   deps.Scheduler,
		store:       store,
		wsMgr:       deps.WsMgr,
		approvalMgr: deps.ApprovalMgr,
		jobMgr:      deps.JobMgr,
		cfgMgr:      deps.CfgMgr,
	}
}

// Handle inspects evt.Text and executes built-in slash commands.
// Non-slash text returns CommandResult{Handled: false}, nil.
func (r *CommandRouter) Handle(ctx context.Context, evt sdk.ChannelEvent) (CommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	cmdName, rest, isCmd := parseSlashCommand(evt.Text)
	if !isCmd {
		return CommandResult{Handled: false}, nil
	}

	channelID, externalChatID := normalizeChatTarget(evt.ChannelID, evt.ExternalChatID)
	senderID := strings.TrimSpace(evt.SenderID)

	switch cmdName {
	case "help":
		return r.handleHelp(), nil
	case "new":
		return r.handleNew(ctx, channelID, externalChatID, senderID, rest)
	case "sessions":
		return r.handleSessions(ctx, channelID, externalChatID, rest)
	case "switch":
		return r.handleSwitch(ctx, channelID, externalChatID, senderID, rest)
	case "bind":
		return r.handleBind(ctx, channelID, externalChatID, senderID, rest)
	case "export":
		return r.handleExport(ctx, channelID, externalChatID, rest)
	case "compact":
		return r.handleCompact(ctx, channelID, externalChatID, rest)
	case "cancel":
		return r.handleCancel(ctx, channelID, externalChatID)
	case "status":
		return r.handleStatus(ctx, channelID, externalChatID)
	default:
		return CommandResult{
			Handled:   true,
			ReplyText: fmt.Sprintf("Unknown command /%s. Use /help to list available commands.", cmdName),
		}, nil
	}
}

func (r *CommandRouter) handleHelp() CommandResult {
	helpText := strings.Join([]string{
		"Available commands:",
		"  /new [chat|task] [workspace]  - Create a new chat or workspace-bound task session and switch to it",
		"  /sessions [limit]             - List recent sessions (default 10)",
		"  /switch <id|index>            - Switch this chat to a session by 1-based index, full ID, or unique prefix",
		"  /bind <workspace>             - Bind a workspace and upgrade the current session to task mode",
		"  /export [jsonl|md]            - Export the current session as Markdown (default) or JSONL",
		"  /compact [focus]              - Summarize earlier messages to free up context window space",
		"  /cancel                       - Cancel the active run, pending approvals, and background jobs",
		"  /status                       - Show session mode, status, workspace, model, approvals, and jobs",
		"  /help                         - Show this help message",
	}, "\n")
	return CommandResult{
		Handled:   true,
		ReplyText: helpText,
	}
}

func (r *CommandRouter) handleNew(ctx context.Context, channelID, externalChatID, senderID, rest string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	mode := sdk.SessionModeChat
	var ws *sdk.Workspace

	if rest != "" {
		modeToken, wsQuery := splitFirstToken(rest)
		switch strings.ToLower(modeToken) {
		case string(sdk.SessionModeChat):
			if wsQuery != "" {
				return CommandResult{
					Handled:   true,
					ReplyText: "Chat mode does not accept a workspace. Usage: /new [chat|task] [workspace_name_or_id]",
				}, nil
			}
			mode = sdk.SessionModeChat

		case string(sdk.SessionModeTask):
			if wsQuery == "" {
				return CommandResult{
					Handled:   true,
					ReplyText: "Usage: /new task <workspace_name_or_id>",
				}, nil
			}
			resolved, replyMsg, err := r.resolveWorkspace(ctx, wsQuery)
			if err != nil {
				return CommandResult{Handled: true}, err
			}
			if replyMsg != "" {
				return CommandResult{Handled: true, ReplyText: replyMsg}, nil
			}
			mode = sdk.SessionModeTask
			ws = resolved

		default:
			return CommandResult{
				Handled:   true,
				ReplyText: fmt.Sprintf("Invalid mode %q. Usage: /new [chat|task] [workspace_name_or_id]", modeToken),
			}, nil
		}
	}

	in := session.CreateSessionInput{Mode: mode}
	if ws != nil {
		in.WorkspaceID = ws.ID
	}

	sess, err := r.store.CreateSession(ctx, in)
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	if err := r.bindings.Upsert(ctx, Binding{
		ChannelID:          channelID,
		ExternalChatID:     externalChatID,
		SessionID:          sess.ID,
		OwnerChannelUserID: senderID,
	}); err != nil {
		return CommandResult{Handled: true}, err
	}

	if ws != nil {
		return CommandResult{
			Handled:   true,
			SessionID: sess.ID,
			ReplyText: formatWorkspaceBindMessage("Created and switched to new task session", sess.ID, ws),
		}, nil
	}

	return CommandResult{
		Handled:   true,
		SessionID: sess.ID,
		ReplyText: fmt.Sprintf("Created and switched to new chat session %s (mode: %s).", sess.ID, sess.Mode),
	}, nil
}

func (r *CommandRouter) handleSessions(ctx context.Context, channelID, externalChatID, rest string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}

	limit := defaultSessionsLimit
	if rest != "" {
		token, extra := splitFirstToken(rest)
		if extra != "" {
			return CommandResult{
				Handled:   true,
				ReplyText: "Usage: /sessions [limit]",
			}, nil
		}
		parsed, err := strconv.Atoi(token)
		if err != nil || parsed <= 0 {
			return CommandResult{
				Handled:   true,
				ReplyText: fmt.Sprintf("Invalid limit %q. Usage: /sessions [limit]", token),
			}, nil
		}
		if parsed > maxSessionsLimit {
			parsed = maxSessionsLimit
		}
		limit = parsed
	}

	var boundSessionID string
	if r.bindings != nil {
		if b, err := r.bindings.Get(ctx, channelID, externalChatID); err == nil {
			boundSessionID = b.SessionID
		} else if !errors.Is(err, sdk.ErrNotFound) {
			return CommandResult{Handled: true}, err
		}
	}

	sessions, err := r.store.ListSessions(ctx, session.ListSessionsFilter{
		IncludeSubagents: false,
		Limit:            limit,
	})
	if err != nil {
		return CommandResult{Handled: true}, err
	}
	if len(sessions) == 0 {
		return CommandResult{
			Handled:   true,
			SessionID: boundSessionID,
			ReplyText: "No sessions found. Use /new to create one.",
		}, nil
	}

	wsNames := map[string]string{}
	if r.wsMgr != nil {
		if workspaces, wsErr := r.wsMgr.List(ctx); wsErr == nil {
			for _, ws := range workspaces {
				wsNames[ws.ID] = ws.Name
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Recent sessions (%d):", len(sessions))
	for i, s := range sessions {
		marker := " "
		currentTag := ""
		if s.ID == boundSessionID {
			marker = "*"
			currentTag = " [current]"
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = session.DefaultSessionTitle
		}
		wsSuffix := ""
		if s.WorkspaceID != "" {
			if name, ok := wsNames[s.WorkspaceID]; ok {
				wsSuffix = fmt.Sprintf(" (ws: %s)", name)
			} else {
				wsSuffix = fmt.Sprintf(" (ws: %s)", shortID(s.WorkspaceID))
			}
		}
		fmt.Fprintf(&b, "\n%d. %s [%s] %s | %s | %s%s%s",
			i+1, marker, shortID(s.ID), s.Mode, s.Status, title, wsSuffix, currentTag)
	}

	return CommandResult{
		Handled:   true,
		SessionID: boundSessionID,
		ReplyText: b.String(),
	}, nil
}

func (r *CommandRouter) handleSwitch(ctx context.Context, channelID, externalChatID, senderID, rest string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	target := strings.TrimSpace(rest)
	if target == "" {
		return CommandResult{
			Handled:   true,
			ReplyText: "Usage: /switch <session_id|1-based-index>",
		}, nil
	}

	targetSess, replyMsg, err := r.resolveSessionTarget(ctx, target)
	if err != nil {
		return CommandResult{Handled: true}, err
	}
	if replyMsg != "" {
		return CommandResult{Handled: true, ReplyText: replyMsg}, nil
	}

	if err := r.bindings.Upsert(ctx, Binding{
		ChannelID:          channelID,
		ExternalChatID:     externalChatID,
		SessionID:          targetSess.ID,
		OwnerChannelUserID: senderID,
	}); err != nil {
		return CommandResult{Handled: true}, err
	}

	title := strings.TrimSpace(targetSess.Title)
	if title == "" {
		title = session.DefaultSessionTitle
	}
	return CommandResult{
		Handled:   true,
		SessionID: targetSess.ID,
		ReplyText: fmt.Sprintf("Switched to session %s (%s | %s | %s).",
			targetSess.ID, targetSess.Mode, targetSess.Status, title),
	}, nil
}

func (r *CommandRouter) handleBind(ctx context.Context, channelID, externalChatID, senderID, rest string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	wsQuery := strings.TrimSpace(rest)
	if wsQuery == "" {
		return CommandResult{
			Handled:   true,
			ReplyText: "Usage: /bind <workspace_name_or_id>",
		}, nil
	}

	ws, replyMsg, err := r.resolveWorkspace(ctx, wsQuery)
	if err != nil {
		return CommandResult{Handled: true}, err
	}
	if replyMsg != "" {
		return CommandResult{Handled: true, ReplyText: replyMsg}, nil
	}

	binding, err := r.bindings.Get(ctx, channelID, externalChatID)
	if err != nil && !errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{Handled: true}, err
	}

	if binding != nil {
		upgraded, upErr := r.store.UpgradeToTask(ctx, binding.SessionID, ws.ID)
		if upErr == nil {
			return CommandResult{
				Handled:   true,
				SessionID: upgraded.ID,
				ReplyText: formatWorkspaceBindMessage("Upgraded session to task mode", upgraded.ID, ws),
			}, nil
		}
		if errors.Is(upErr, session.ErrSessionBusy) {
			return CommandResult{
				Handled:   true,
				SessionID: binding.SessionID,
				ReplyText: fmt.Sprintf("Cannot bind workspace while session %s is busy. Use /cancel first.", shortID(binding.SessionID)),
			}, nil
		}
		if !errors.Is(upErr, sdk.ErrNotFound) {
			return CommandResult{Handled: true}, upErr
		}
		// Bound session was deleted: fall through and create a fresh task session.
	}

	sess, err := r.store.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
	})
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	if err := r.bindings.Upsert(ctx, Binding{
		ChannelID:          channelID,
		ExternalChatID:     externalChatID,
		SessionID:          sess.ID,
		OwnerChannelUserID: senderID,
	}); err != nil {
		return CommandResult{Handled: true}, err
	}

	return CommandResult{
		Handled:   true,
		SessionID: sess.ID,
		ReplyText: formatWorkspaceBindMessage("Created and bound new task session", sess.ID, ws),
	}, nil
}

func (r *CommandRouter) handleExport(ctx context.Context, channelID, externalChatID, rest string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	format := "md"
	if rest != "" {
		token, extra := splitFirstToken(rest)
		if extra != "" {
			return CommandResult{
				Handled:   true,
				ReplyText: "Usage: /export [jsonl|md]",
			}, nil
		}
		switch strings.ToLower(token) {
		case "md", "markdown":
			format = "md"
		case "jsonl":
			format = "jsonl"
		default:
			return CommandResult{
				Handled:   true,
				ReplyText: fmt.Sprintf("Unsupported export format %q. Usage: /export [jsonl|md]", token),
			}, nil
		}
	}

	binding, err := r.bindings.Get(ctx, channelID, externalChatID)
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: "No session is currently bound to this chat. Use /new or /switch first.",
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	var buf bytes.Buffer
	switch format {
	case "jsonl":
		err = r.store.ExportJSONL(ctx, binding.SessionID, &buf)
	default:
		err = r.store.ExportMarkdown(ctx, binding.SessionID, &buf)
	}
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: fmt.Sprintf("Bound session %s no longer exists. Use /new or /switch.", shortID(binding.SessionID)),
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	return CommandResult{
		Handled:       true,
		SessionID:     binding.SessionID,
		ExportFormat:  format,
		ExportContent: buf.String(),
		ReplyText:     fmt.Sprintf("Exported session %s as %s (%d bytes).", binding.SessionID, format, buf.Len()),
	}, nil
}

func (r *CommandRouter) handleCompact(ctx context.Context, channelID, externalChatID, rest string) (CommandResult, error) {
	if r.scheduler == nil {
		return CommandResult{Handled: true}, errors.New("channel: scheduler is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	binding, err := r.bindings.Get(ctx, channelID, externalChatID)
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: "No session is currently bound to this chat. Use /new or /switch first.",
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	res, err := r.scheduler.CompactSession(ctx, binding.SessionID, strings.TrimSpace(rest))
	if err != nil {
		switch {
		case errors.Is(err, session.ErrSessionBusy):
			return CommandResult{
				Handled:   true,
				SessionID: binding.SessionID,
				ReplyText: fmt.Sprintf("Cannot compact while session %s is busy. Use /cancel first or wait for completion.", shortID(binding.SessionID)),
			}, nil
		case errors.Is(err, session.ErrNothingToCompact):
			return CommandResult{
				Handled:   true,
				SessionID: binding.SessionID,
				ReplyText: "Conversation history is too short to compact yet (at least one completed turn is required).",
			}, nil
		case errors.Is(err, sdk.ErrNotFound):
			return CommandResult{
				Handled:   true,
				SessionID: binding.SessionID,
				ReplyText: fmt.Sprintf("Bound session %s no longer exists.", shortID(binding.SessionID)),
			}, nil
		default:
			return CommandResult{
				Handled:   true,
				SessionID: binding.SessionID,
				ReplyText: fmt.Sprintf("Context compaction failed: %v", err),
			}, nil
		}
	}

	savedPct := 0
	if res.EstimatedBeforeTokens > 0 && res.EstimatedAfterTokens < res.EstimatedBeforeTokens {
		savedPct = ((res.EstimatedBeforeTokens - res.EstimatedAfterTokens) * 100) / res.EstimatedBeforeTokens
	}
	reply := fmt.Sprintf(
		"Context compacted (%d events summarized, %d recent messages kept): ~%d → ~%d tokens (saved ~%d%%).",
		res.CompactedEventCount,
		res.KeptRecentMessages,
		res.EstimatedBeforeTokens,
		res.EstimatedAfterTokens,
		savedPct,
	)
	return CommandResult{
		Handled:   true,
		SessionID: binding.SessionID,
		ReplyText: reply,
	}, nil
}

func (r *CommandRouter) handleCancel(ctx context.Context, channelID, externalChatID string) (CommandResult, error) {
	if r.scheduler == nil {
		return CommandResult{Handled: true}, errors.New("channel: scheduler is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	binding, err := r.bindings.Get(ctx, channelID, externalChatID)
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: "No session is currently bound to this chat.",
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	if err := r.scheduler.CancelSession(ctx, binding.SessionID); err != nil {
		if errors.Is(err, sdk.ErrNotFound) {
			return CommandResult{
				Handled:   true,
				ReplyText: fmt.Sprintf("Bound session %s no longer exists.", shortID(binding.SessionID)),
			}, nil
		}
		return CommandResult{Handled: true}, err
	}

	return CommandResult{
		Handled:   true,
		SessionID: binding.SessionID,
		ReplyText: fmt.Sprintf("Cancelled active run, pending approvals, and running jobs for session %s.", binding.SessionID),
	}, nil
}

func (r *CommandRouter) handleStatus(ctx context.Context, channelID, externalChatID string) (CommandResult, error) {
	if r.store == nil {
		return CommandResult{Handled: true}, errors.New("channel: session store is not configured")
	}
	if r.bindings == nil {
		return CommandResult{Handled: true}, errors.New("channel: binding store is not configured")
	}

	binding, err := r.bindings.Get(ctx, channelID, externalChatID)
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: "No session is currently bound to this chat. Use /new to create one or send a message to auto-start a chat session.",
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	sess, err := r.store.GetSession(ctx, binding.SessionID)
	if errors.Is(err, sdk.ErrNotFound) {
		return CommandResult{
			Handled:   true,
			ReplyText: fmt.Sprintf("Bound session %s no longer exists. Use /new or /switch.", shortID(binding.SessionID)),
		}, nil
	}
	if err != nil {
		return CommandResult{Handled: true}, err
	}

	var ws *sdk.Workspace
	if sess.WorkspaceID != "" && r.wsMgr != nil {
		loaded, wsErr := r.wsMgr.Get(ctx, sess.WorkspaceID)
		if wsErr == nil {
			ws = loaded
		} else if !errors.Is(wsErr, sdk.ErrNotFound) {
			return CommandResult{Handled: true}, wsErr
		}
	}

	pendingApprovals := 0
	if r.approvalMgr != nil {
		recs, apErr := r.approvalMgr.ListPending(ctx, sess.ID)
		if apErr != nil {
			return CommandResult{Handled: true}, apErr
		}
		pendingApprovals = len(recs)
	}

	runningJobs := 0
	if r.jobMgr != nil {
		jobList, jobErr := r.jobMgr.ListBySession(ctx, sess.ID)
		if jobErr != nil {
			return CommandResult{Handled: true}, jobErr
		}
		for _, j := range jobList {
			if j.Status == jobs.StatusRunning {
				runningJobs++
			}
		}
	}

	modelSummary := r.describeActiveModel(sess)

	var b strings.Builder
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = session.DefaultSessionTitle
	}
	fmt.Fprintf(&b, "Session: %s (%s)\n", sess.ID, title)
	fmt.Fprintf(&b, "Mode: %s\n", sess.Mode)
	fmt.Fprintf(&b, "Status: %s\n", sess.Status)
	fmt.Fprintf(&b, "Incognito: %t\n", sess.Incognito)
	if ws != nil {
		fmt.Fprintf(&b, "Workspace: %s (%s)\n", ws.Name, ws.ID)
		if len(ws.Paths) > 0 {
			b.WriteString("Workspace Paths:\n")
			for _, wp := range ws.Paths {
				if wp.Readonly {
					fmt.Fprintf(&b, "  - %s (readonly)\n", wp.Path)
				} else {
					fmt.Fprintf(&b, "  - %s\n", wp.Path)
				}
			}
		} else {
			b.WriteString("Workspace Paths: none\n")
		}
	} else if sess.WorkspaceID != "" {
		fmt.Fprintf(&b, "Workspace: %s\n", sess.WorkspaceID)
	} else {
		b.WriteString("Workspace: none\n")
	}
	fmt.Fprintf(&b, "Model: %s\n", modelSummary)
	fmt.Fprintf(&b, "Pending Approvals: %d\n", pendingApprovals)
	fmt.Fprintf(&b, "Running Background Jobs: %d", runningJobs)

	return CommandResult{
		Handled:   true,
		SessionID: sess.ID,
		ReplyText: b.String(),
	}, nil
}

func (r *CommandRouter) resolveSessionTarget(ctx context.Context, target string) (*sdk.Session, string, error) {
	if sess, err := r.store.GetSession(ctx, target); err == nil {
		return sess, "", nil
	} else if !errors.Is(err, sdk.ErrNotFound) {
		return nil, "", err
	}

	rootSessions, err := r.store.ListSessions(ctx, session.ListSessionsFilter{
		IncludeSubagents: false,
	})
	if err != nil {
		return nil, "", err
	}

	if idx, convErr := strconv.Atoi(target); convErr == nil && idx >= 1 && idx <= len(rootSessions) {
		chosen := rootSessions[idx-1]
		return &chosen, "", nil
	}

	lowerTarget := strings.ToLower(target)
	var matches []sdk.Session
	for _, s := range rootSessions {
		if strings.HasPrefix(strings.ToLower(s.ID), lowerTarget) {
			matches = append(matches, s)
		}
	}

	switch len(matches) {
	case 1:
		chosen := matches[0]
		return &chosen, "", nil
	case 0:
		return nil, fmt.Sprintf("Session %q not found. Use /sessions to list available sessions.", target), nil
	default:
		return nil, fmt.Sprintf("Session prefix %q is ambiguous (%d matches). Provide more characters or use a 1-based index from /sessions.", target, len(matches)), nil
	}
}

func (r *CommandRouter) resolveWorkspace(ctx context.Context, rawQuery string) (*sdk.Workspace, string, error) {
	if r.wsMgr == nil {
		return nil, "Workspace manager is not configured.", nil
	}

	query := stripMatchingQuotes(strings.TrimSpace(rawQuery))
	if query == "" {
		return nil, "Workspace name or ID must not be empty.", nil
	}

	if ws, err := r.wsMgr.Get(ctx, query); err == nil {
		return ws, "", nil
	} else if !errors.Is(err, sdk.ErrNotFound) {
		return nil, "", err
	}

	workspaces, err := r.wsMgr.List(ctx)
	if err != nil {
		return nil, "", err
	}

	var nameMatches []sdk.Workspace
	for _, ws := range workspaces {
		if strings.EqualFold(strings.TrimSpace(ws.Name), query) {
			nameMatches = append(nameMatches, ws)
		}
	}
	if len(nameMatches) == 1 {
		chosen := nameMatches[0]
		return &chosen, "", nil
	}
	if len(nameMatches) > 1 {
		ids := make([]string, 0, len(nameMatches))
		for _, ws := range nameMatches {
			ids = append(ids, ws.ID)
		}
		return nil, fmt.Sprintf("Multiple workspaces match name %q (%s). Specify the workspace ID.", query, strings.Join(ids, ", ")), nil
	}

	lowerQuery := strings.ToLower(query)
	var prefixMatches []sdk.Workspace
	for _, ws := range workspaces {
		if strings.HasPrefix(strings.ToLower(ws.ID), lowerQuery) {
			prefixMatches = append(prefixMatches, ws)
		}
	}
	if len(prefixMatches) == 1 {
		chosen := prefixMatches[0]
		return &chosen, "", nil
	}
	if len(prefixMatches) > 1 {
		return nil, fmt.Sprintf("Workspace ID prefix %q is ambiguous (%d matches). Provide more characters.", query, len(prefixMatches)), nil
	}

	return nil, fmt.Sprintf("Workspace %q not found.", query), nil
}

func (r *CommandRouter) describeActiveModel(sess *sdk.Session) string {
	var cfg *config.EffectiveConfig
	if r.cfgMgr != nil {
		cfg = r.cfgMgr.Current()
	}
	if cfg == nil {
		cfg = config.DefaultEffectiveConfig()
	}

	primaryProvider := strings.TrimSpace(cfg.Models.Roles.PrimaryProviderID)
	primaryModel := strings.TrimSpace(cfg.Models.Roles.PrimaryModel)

	if sess != nil && strings.TrimSpace(sess.ModelOverride) != "" {
		override := strings.TrimSpace(sess.ModelOverride)
		if primaryProvider != "" {
			return fmt.Sprintf("%s / %s (session override)", primaryProvider, override)
		}
		return fmt.Sprintf("%s (session override)", override)
	}

	if primaryProvider != "" && primaryModel != "" {
		return fmt.Sprintf("%s / %s", primaryProvider, primaryModel)
	}
	if primaryModel != "" {
		return primaryModel
	}
	if primaryProvider != "" {
		for _, p := range cfg.Models.Providers {
			if p.ID == primaryProvider && strings.TrimSpace(p.DefaultModel) != "" {
				return fmt.Sprintf("%s / %s", primaryProvider, strings.TrimSpace(p.DefaultModel))
			}
		}
		return primaryProvider
	}
	for _, p := range cfg.Models.Providers {
		if !p.Enabled {
			continue
		}
		if strings.TrimSpace(p.DefaultModel) != "" {
			return fmt.Sprintf("%s / %s", p.ID, strings.TrimSpace(p.DefaultModel))
		}
		return p.ID
	}
	if base := strings.TrimSpace(cfg.Models.DefaultBaseURL); base != "" {
		return fmt.Sprintf("default (%s)", base)
	}
	return "unconfigured"
}

func formatWorkspaceBindMessage(prefix, sessionID string, ws *sdk.Workspace) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s.\n", prefix, sessionID)
	fmt.Fprintf(&b, "Workspace: %s (%s)", ws.Name, ws.ID)
	if len(ws.Paths) > 0 {
		b.WriteString("\nPaths:")
		for _, wp := range ws.Paths {
			if wp.Readonly {
				fmt.Fprintf(&b, "\n  - %s (readonly)", wp.Path)
			} else {
				fmt.Fprintf(&b, "\n  - %s", wp.Path)
			}
		}
	}
	return b.String()
}

func parseSlashCommand(text string) (cmdName, rest string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	rawCmd, args := splitFirstToken(trimmed)
	if len(rawCmd) <= 1 {
		return "", "", false
	}
	name := rawCmd[1:]
	// Do not swallow Unix file paths like "/Users/foo/bar" or "/etc/hosts".
	if strings.Contains(name, "/") {
		return "", "", false
	}
	if atIdx := strings.IndexByte(name, '@'); atIdx > 0 {
		name = name[:atIdx]
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "", "", false
	}
	return name, args, true
}

func splitFirstToken(s string) (first, rest string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	idx := strings.IndexAny(s, " \t\r\n")
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx+1:])
}

func stripMatchingQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	return s
}

func normalizeChatTarget(channelID, externalChatID string) (string, string) {
	channelID = strings.TrimSpace(channelID)
	if channelID == "" {
		channelID = session.DefaultChannelDesktop
	}
	externalChatID = strings.TrimSpace(externalChatID)
	if externalChatID == "" {
		externalChatID = "default"
	}
	return channelID, externalChatID
}

func shortID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= shortIDLength {
		return id
	}
	return id[:shortIDLength]
}
