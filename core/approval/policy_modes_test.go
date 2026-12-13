package approval

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

type stubRiskTool struct {
	name    string
	risk    sdk.RiskLevel
	summary json.RawMessage
}

func (s *stubRiskTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{Name: s.name}
}

func (s *stubRiskTool) AllowedInChat() bool {
	return false
}

func (s *stubRiskTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return s.risk, s.summary, nil
}

func (s *stubRiskTool) Execute(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.ToolResult, error) {
	return sdk.ToolResult{}, nil
}

func TestSessionApprovalPolicies(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(nil, nil, nil, nil)

	writeTool := &stubRiskTool{
		name:    "fs_write",
		risk:    sdk.RiskL2Session,
		summary: json.RawMessage(`{"path":"/tmp/a.txt"}`),
	}
	safeShellTool := &stubRiskTool{
		name:    "shell_exec",
		risk:    sdk.RiskL3Always,
		summary: json.RawMessage(`{"command":"pwd; ls -la && git status"}`),
	}
	destructiveShellTool := &stubRiskTool{
		name:    "shell_exec",
		risk:    sdk.RiskL3Always,
		summary: json.RawMessage(`{"command":"rm -rf /tmp/foo"}`),
	}
	findDeleteShellTool := &stubRiskTool{
		name:    "shell_exec",
		risk:    sdk.RiskL3Always,
		summary: json.RawMessage(`{"command":"find . -delete"}`),
	}
	deleteTool := &stubRiskTool{
		name:    "fs_delete",
		risk:    sdk.RiskL3Always,
		summary: json.RawMessage(`{"path":"/tmp/a.txt"}`),
	}

	// 1. Default policy: L2 asks, L3 asks
	_, dec, _, err := mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalDefault}, writeTool, nil)
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("default + L2 = (%s, %v), want ask", dec, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalDefault}, safeShellTool, nil)
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("default + safe shell = (%s, %v), want ask", dec, err)
	}

	// 2. Smart policy: L2 auto-allows, safe read-only shell auto-allows, destructive/mutating shell & fs_delete still ask
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalSmart}, writeTool, nil)
	if err != nil || dec != sdk.DecisionAllow {
		t.Fatalf("smart + L2 = (%s, %v), want allow", dec, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalSmart}, safeShellTool, nil)
	if err != nil || dec != sdk.DecisionAllow {
		t.Fatalf("smart + safe read-only shell = (%s, %v), want allow", dec, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalSmart}, destructiveShellTool, nil)
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("smart + destructive shell = (%s, %v), want ask", dec, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalSmart}, findDeleteShellTool, nil)
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("smart + find -delete = (%s, %v), want ask", dec, err)
	}
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalSmart}, deleteTool, nil)
	if err != nil || dec != sdk.DecisionAsk {
		t.Fatalf("smart + fs_delete = (%s, %v), want ask", dec, err)
	}

	// 3. Allow All policy: L2 & L3 auto-allow (enterprise deny still runs earlier when configured)
	_, dec, _, err = mgr.EvaluateToolCall(ctx, sdk.ToolExecContext{ApprovalPolicy: sdk.SessionApprovalAllowAll}, destructiveShellTool, nil)
	if err != nil || dec != sdk.DecisionAllow {
		t.Fatalf("allow_all + L3 = (%s, %v), want allow", dec, err)
	}
}
