package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/tools"
	"github.com/owl-agent/owl/core/workspace"
)

func TestParseStandardMCPJSONShapes(t *testing.T) {
	// 1. Standard mcpServers wrapper with stdio + streamable-http + sse + disabled flag.
	standard := `{
		"mcpServers": {
			"filesystem": {
				"command": "npx",
				"args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
				"env": {"NODE_ENV": "production"}
			},
			"remote-api": {
				"type": "streamable-http",
				"url": "https://mcp.example.com/mcp",
				"headers": {"Authorization": "Bearer secret"},
				"allowedInChat": true
			},
			"legacy-sse": {
				"url": "https://mcp.example.com/sse",
				"disabled": true
			}
		}
	}`
	list, err := ParseStandardMCPJSON([]byte(standard), ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ParseStandardMCPJSON standard: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 servers, got %d", len(list))
	}
	byName := map[string]ServerConfig{}
	for _, s := range list {
		byName[s.Name] = s
	}
	if byName["filesystem"].Transport != TransportStdio || byName["filesystem"].Command != "npx" || !byName["filesystem"].Enabled {
		t.Fatalf("unexpected filesystem config: %+v", byName["filesystem"])
	}
	if byName["remote-api"].Transport != TransportHTTP || !byName["remote-api"].AllowedInChat {
		t.Fatalf("unexpected remote-api config: %+v", byName["remote-api"])
	}
	if byName["legacy-sse"].Transport != TransportSSE || byName["legacy-sse"].Enabled {
		t.Fatalf("unexpected legacy-sse config: %+v", byName["legacy-sse"])
	}

	// 2. VS Code "servers" wrapper scoped to workspace (allowed_in_chat must be forced false).
	vscode := `{"servers":{"proj-mcp":{"command":"uvx","args":["mcp-server-git"],"allowed_in_chat":true}}}`
	wsList, err := ParseStandardMCPJSON([]byte(vscode), ScopeWorkspace, "ws-1")
	if err != nil {
		t.Fatalf("ParseStandardMCPJSON vscode: %v", err)
	}
	if len(wsList) != 1 || wsList[0].Scope != ScopeWorkspace || wsList[0].WorkspaceID != "ws-1" || wsList[0].AllowedInChat {
		t.Fatalf("unexpected workspace server: %+v", wsList)
	}

	// 3. Direct map without mcpServers wrapper.
	directMap := `{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]}}`
	dmList, err := ParseStandardMCPJSON([]byte(directMap), ScopeGlobal, "")
	if err != nil || len(dmList) != 1 || dmList[0].Name != "github" {
		t.Fatalf("direct map parse failed: list=%+v err=%v", dmList, err)
	}

	// 4. Single server object.
	single := `{"name":"solo","url":"https://solo.example.com/mcp"}`
	sList, err := ParseStandardMCPJSON([]byte(single), ScopeGlobal, "")
	if err != nil || len(sList) != 1 || sList[0].Name != "solo" || sList[0].Transport != TransportHTTP {
		t.Fatalf("single server parse failed: list=%+v err=%v", sList, err)
	}

	// 5. Array of server objects.
	arr := `[{"name":"a","command":"echo"},{"name":"b","url":"https://b.example.com/sse"}]`
	aList, err := ParseStandardMCPJSON([]byte(arr), ScopeGlobal, "")
	if err != nil || len(aList) != 2 {
		t.Fatalf("array parse failed: list=%+v err=%v", aList, err)
	}
}

func TestImportServersConflictStrategies(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(db, workspace.NewManager(db), tools.NewRegistry(), nil)
	defer func() { _ = mgr.Close() }()

	noConnect := false
	raw1 := `{"mcpServers":{"alpha":{"command":"echo","args":["one"]},"beta":{"url":"https://beta.example.com/mcp"}}}`
	res1, err := mgr.ImportServers(ctx, ImportInput{
		RawJSON:     raw1,
		Scope:       ScopeGlobal,
		AutoConnect: &noConnect,
	})
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if len(res1.Created) != 2 || len(res1.Updated) != 0 || len(res1.Skipped) != 0 {
		t.Fatalf("unexpected first import result: %+v", res1)
	}

	// Re-import with default skip strategy.
	raw2 := `{"mcpServers":{"alpha":{"command":"echo","args":["two"]},"gamma":{"command":"echo","args":["three"]}}}`
	res2, err := mgr.ImportServers(ctx, ImportInput{
		RawJSON:          raw2,
		Scope:            ScopeGlobal,
		ConflictStrategy: ConflictSkip,
		AutoConnect:      &noConnect,
	})
	if err != nil {
		t.Fatalf("skip import: %v", err)
	}
	if len(res2.Created) != 1 || len(res2.Skipped) != 1 || res2.Skipped[0] != "alpha" {
		t.Fatalf("unexpected skip import result: %+v", res2)
	}

	// Re-import with overwrite strategy.
	res3, err := mgr.ImportServers(ctx, ImportInput{
		RawJSON:          raw2,
		Scope:            ScopeGlobal,
		ConflictStrategy: ConflictOverwrite,
		AutoConnect:      &noConnect,
	})
	if err != nil {
		t.Fatalf("overwrite import: %v", err)
	}
	if len(res3.Updated) != 2 || len(res3.Created) != 0 || len(res3.Skipped) != 0 {
		t.Fatalf("unexpected overwrite import result: %+v", res3)
	}
	if len(res3.Updated[0].Args) == 0 || (res3.Updated[0].Name == "alpha" && res3.Updated[0].Args[0] != "two") {
		t.Fatalf("expected updated args for alpha, got %+v", res3.Updated)
	}
}
