package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultProbeTimeout      = 12 * time.Second
	probeSessionNewTimeout   = 6 * time.Second
)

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
			SupportsForkSession:    true,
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

	// Best-effort model + slash command discovery via lightweight session/new so UI model switchers
	// and `/` autocomplete menus show available ACP models and commands immediately.
	if tmpCWD, mkErr := os.MkdirTemp("", "owl-acp-probe-*"); mkErr == nil {
		defer func() { _ = os.RemoveAll(tmpCWD) }()
		var (
			cmdMu    sync.Mutex
			cmds     []sdk.RuntimeCommand
			cmdsCh   = make(chan struct{}, 1)
		)
		client.SetHandlers(nil, func(method string, params json.RawMessage) {
			if method != MethodSessionUpdate {
				return
			}
			var p sessionUpdateParams
			if err := json.Unmarshal(params, &p); err != nil {
				return
			}
			var upd sessionUpdateEnvelope
			if err := json.Unmarshal(p.Update, &upd); err != nil {
				return
			}
			if upd.SessionUpdate == "available_commands_update" {
				parsed := convertAvailableCommands(upd.AvailableCommands)
				cmdMu.Lock()
				cmds = parsed
				cmdMu.Unlock()
				select {
				case cmdsCh <- struct{}{}:
				default:
				}
			}
		})

		sessCtx, sessCancel := context.WithTimeout(probeCtx, probeSessionNewTimeout)
		var newRes sessionNewResult
		if err := client.Call(sessCtx, MethodSessionNew, sessionNewParams{
			CWD:        tmpCWD,
			MCPServers: []any{},
		}, &newRes); err == nil {
			discovered := extractSessionModels(newRes)
			res.Capabilities.CurrentModel = discovered.CurrentModel
			res.Capabilities.AvailableModels = discovered.AvailableModels
			// Give agents (e.g. claude-agent-acp) a brief window to flush the trailing available_commands_update notification.
			select {
			case <-cmdsCh:
			case <-time.After(350 * time.Millisecond):
			case <-sessCtx.Done():
			}
			cmdMu.Lock()
			if len(cmds) > 0 {
				res.Capabilities.AvailableCommands = cmds
			}
			cmdMu.Unlock()
		}
		sessCancel()
	}

	return res
}
