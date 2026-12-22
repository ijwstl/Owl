package acp

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const defaultProbeTimeout = 5 * time.Second

// CheckCommandAvailability performs a fast PATH/file lookup without spawning the subprocess.
func CheckCommandAvailability(command string) (available bool, resolvedPath string) {
	command = strings.TrimSpace(command)
	if command == "" {
		return false, ""
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		return false, ""
	}
	return true, resolved
}

// Probe verifies command availability, launches the ACP binary, runs an initialize handshake
// with a 5-second timeout, records negotiated capabilities, and cleanly terminates the process.
func Probe(ctx context.Context, cfg sdk.AgentRuntimeConfig, clientVersion string, logger *slog.Logger) sdk.RuntimeProbeResult {
	res := sdk.RuntimeProbeResult{
		RuntimeID: cfg.ID,
		Kind:      cfg.Kind,
		Command:   cfg.Command,
	}

	if cfg.Kind == sdk.RuntimeKindNative {
		res.Available = true
		res.Capabilities = sdk.RuntimeCapabilities{
			SupportsMultiRoot:      true,
			SupportsLoadSession:    true,
			SupportsMCPServers:     true,
			SupportsApprovalBridge: true,
			AgentName:              "Owl Native",
		}
		return res
	}

	ok, resolved := CheckCommandAvailability(cfg.Command)
	res.ResolvedPath = resolved
	if !ok {
		res.Error = fmt.Sprintf("command %q not found in PATH", cfg.Command)
		return res
	}

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	start := time.Now()
	client, err := StartStdioClient(StartOptions{
		RuntimeID: cfg.ID,
		Command:   resolved,
		Args:      cfg.Args,
		Env:       cfg.Env,
		Logger:    logger,
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer client.Stop()

	ver := strings.TrimSpace(clientVersion)
	if ver == "" {
		ver = "0.5.0"
	}

	var initRes initializeResult
	if err := client.Call(probeCtx, MethodInitialize, initializeParams{
		ProtocolVersion: ProtocolVersion,
		ClientInfo: implementationInfo{
			Name:    "owl",
			Title:   "Owl",
			Version: ver,
		},
		ClientCapabilities: clientCapabilities{
			FS: fsClientCapabilities{
				ReadTextFile:  false,
				WriteTextFile: false,
			},
			Terminal: false,
		},
	}, &initRes); err != nil {
		res.Error = err.Error()
		return res
	}

	res.Available = true
	res.LatencyMs = time.Since(start).Milliseconds()
	res.Capabilities = parseAgentCapabilities(initRes)

	// Best-effort model discovery via lightweight session/new so UI model switchers show available ACP models immediately.
	if tmpCWD, mkErr := os.MkdirTemp("", "owl-acp-probe-*"); mkErr == nil {
		defer func() { _ = os.RemoveAll(tmpCWD) }()
		sessCtx, sessCancel := context.WithTimeout(probeCtx, 2*time.Second)
		var newRes sessionNewResult
		if err := client.Call(sessCtx, MethodSessionNew, sessionNewParams{
			CWD:        tmpCWD,
			MCPServers: []acpMCPServer{},
		}, &newRes); err == nil && newRes.Models != nil {
			res.Capabilities.CurrentModel = strings.TrimSpace(newRes.Models.CurrentModelID)
			res.Capabilities.AvailableModels = extractModelIDs(newRes.Models)
		}
		sessCancel()
	}

	return res
}
