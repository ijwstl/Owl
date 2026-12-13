package mcp

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const probeBinaryTimeout = 2 * time.Second

// RuntimeBinaryStatus reports local availability and version metadata for an MCP runtime dependency.
type RuntimeBinaryStatus struct {
	Name        string `json:"name"`
	Available   bool   `json:"available"`
	Path        string `json:"path,omitempty"`
	Version     string `json:"version,omitempty"`
	InstallHint string `json:"install_hint,omitempty"`
}

var probedBinaries = []string{
	"node",
	"npm",
	"npx",
	"python3",
	"uv",
	"uvx",
	"git",
	"docker",
}

// ProbeEnvironment checks common MCP runtime binaries (node, npm, npx, python3, uv, uvx, git, docker)
// concurrently via exec.LookPath + "--version" (with a 2s per-binary timeout) and returns
// OS-appropriate install hints for missing binaries.
func ProbeEnvironment(ctx context.Context) []RuntimeBinaryStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	results := make([]RuntimeBinaryStatus, len(probedBinaries))
	var wg sync.WaitGroup

	for i, bin := range probedBinaries {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			results[idx] = probeSingleBinary(ctx, name)
		}(i, bin)
	}

	wg.Wait()
	return results
}

func probeSingleBinary(ctx context.Context, name string) RuntimeBinaryStatus {
	st := RuntimeBinaryStatus{
		Name: name,
	}

	binPath, err := exec.LookPath(name)
	if err != nil {
		st.Available = false
		st.InstallHint = installHintForBinary(name, runtime.GOOS)
		return st
	}

	st.Available = true
	st.Path = binPath

	binCtx, cancel := context.WithTimeout(ctx, probeBinaryTimeout)
	defer cancel()

	out, err := exec.CommandContext(binCtx, binPath, "--version").CombinedOutput()
	if err == nil {
		st.Version = firstNonEmptyLine(string(out))
	} else if line := firstNonEmptyLine(string(out)); line != "" {
		st.Version = line
	}
	return st
}

func firstNonEmptyLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if len(trimmed) > 120 {
				return trimmed[:120]
			}
			return trimmed
		}
	}
	return ""
}

func installHintForBinary(name, goos string) string {
	switch goos {
	case "darwin":
		switch name {
		case "node", "npm", "npx":
			return "brew install node"
		case "python3":
			return "brew install python"
		case "uv", "uvx":
			return "brew install uv"
		case "git":
			return "brew install git"
		case "docker":
			return "brew install --cask docker"
		}
	case "windows":
		switch name {
		case "node", "npm", "npx":
			return "winget install OpenJS.NodeJS.LTS"
		case "python3":
			return "winget install Python.Python.3"
		case "uv", "uvx":
			return "winget install astral-sh.uv"
		case "git":
			return "winget install Git.Git"
		case "docker":
			return "winget install Docker.DockerDesktop"
		}
	default:
		switch name {
		case "node", "npm", "npx":
			return "Install Node.js LTS from https://nodejs.org (e.g. sudo apt install nodejs npm)"
		case "python3":
			return "Install Python 3 via your package manager (e.g. sudo apt install python3)"
		case "uv", "uvx":
			return "curl -LsSf https://astral.sh/uv/install.sh | sh"
		case "git":
			return "Install Git via your package manager (e.g. sudo apt install git)"
		case "docker":
			return "Install Docker Engine from https://docs.docker.com/engine/install/"
		}
	}
	return "Install " + name + " and ensure it is available on PATH"
}
