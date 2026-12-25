package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

// BuiltinRuntimePresets returns the default built-in AgentRuntime definitions seeded idempotently on startup.
func BuiltinRuntimePresets() []sdk.AgentRuntimeConfig {
	return []sdk.AgentRuntimeConfig{
		{
			ID:      sdk.DefaultRuntimeID,
			Name:    "Owl Native",
			Kind:    sdk.RuntimeKindNative,
			Preset:  "native",
			Enabled: true,
			Builtin: true,
		},
		{
			ID:         "acp-claude",
			Name:       "Claude Code",
			Kind:       sdk.RuntimeKindACP,
			Preset:     "claude_code",
			Command:    "claude-agent-acp",
			Args:       []string{},
			Env:        map[string]string{},
			AddDirFlag: "--add-dir",
			Enabled:    true,
			Builtin:    true,
		},
		{
			ID:      "acp-codex",
			Name:    "Codex",
			Kind:    sdk.RuntimeKindACP,
			Preset:  "codex",
			Command: "codex-acp",
			Args:    []string{},
			Env:     map[string]string{},
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "acp-gemini",
			Name:    "Gemini CLI",
			Kind:    sdk.RuntimeKindACP,
			Preset:  "gemini",
			Command: "gemini",
			Args:    []string{"--acp"},
			Env:     map[string]string{},
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "acp-dsh",
			Name:    "DeepSeek Harness",
			Kind:    sdk.RuntimeKindACP,
			Preset:  "dsh",
			Command: "dsh",
			Args:    []string{"--profile", "acp"},
			Env:     map[string]string{},
			Enabled: true,
			Builtin: true,
		},
		{
			ID:      "acp-opencode",
			Name:    "OpenCode",
			Kind:    sdk.RuntimeKindACP,
			Preset:  "opencode",
			Command: "opencode",
			Args:    []string{"acp"},
			Env:     map[string]string{},
			Enabled: true,
			Builtin: true,
		},
	}
}

// IsBuiltinRuntimeID reports whether id belongs to one of Owl's built-in runtime presets.
func IsBuiltinRuntimeID(id string) bool {
	id = strings.TrimSpace(id)
	for _, preset := range BuiltinRuntimePresets() {
		if preset.ID == id {
			return true
		}
	}
	return false
}

// EnsureBuiltinRuntimes idempotently seeds built-in runtime presets without overwriting user edits.
func (d *DB) EnsureBuiltinRuntimes(ctx context.Context) error {
	if d == nil || d.writer == nil {
		return errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().UnixMilli()
	for _, rt := range BuiltinRuntimePresets() {
		argsJSON, err := marshalStringSlice(rt.Args)
		if err != nil {
			return fmt.Errorf("storage: marshal runtime args %s: %w", rt.ID, err)
		}
		envJSON, err := marshalStringMap(rt.Env)
		if err != nil {
			return fmt.Errorf("storage: marshal runtime env %s: %w", rt.ID, err)
		}
		enabled := 0
		if rt.Enabled {
			enabled = 1
		}
		if _, err := d.writer.ExecContext(ctx, `
			INSERT OR IGNORE INTO agent_runtimes(
				id, name, kind, preset, command, args_json, env_json, add_dir_flag, enabled, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			rt.ID,
			rt.Name,
			rt.Kind,
			rt.Preset,
			rt.Command,
			argsJSON,
			envJSON,
			rt.AddDirFlag,
			enabled,
			now,
			now,
		); err != nil {
			return fmt.Errorf("storage: seed builtin runtime %s: %w", rt.ID, err)
		}
	}

	// One-way migration for untouched legacy Claude ACP default (zed-industries/claude-code-acp -> agentclientprotocol/claude-agent-acp).
	// User-customized commands (e.g. absolute paths) are preserved untouched.
	if _, err := d.writer.ExecContext(ctx, `
		UPDATE agent_runtimes
		SET command = 'claude-agent-acp', updated_at = ?
		WHERE id = 'acp-claude' AND command = 'claude-code-acp'
	`, now); err != nil {
		return fmt.Errorf("storage: migrate legacy acp-claude command: %w", err)
	}
	return nil
}

// ListRuntimes returns all persisted AgentRuntimeConfig records ordered with owl-native first,
// then built-in ACP presets, then custom runtimes by creation time.
func (d *DB) ListRuntimes(ctx context.Context) ([]sdk.AgentRuntimeConfig, error) {
	if d == nil || d.reader == nil {
		return nil, errors.New("storage: db reader is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := d.reader.QueryContext(ctx, `
		SELECT id, name, kind, preset, command, args_json, env_json, add_dir_flag, enabled, created_at, updated_at
		FROM agent_runtimes
		ORDER BY CASE WHEN id = 'owl-native' THEN 0 WHEN kind = 'native' THEN 1 ELSE 2 END, created_at ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list agent_runtimes: %w", err)
	}
	defer rows.Close()

	var out []sdk.AgentRuntimeConfig
	for rows.Next() {
		cfg, err := scanAgentRuntime(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, cfg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate agent_runtimes: %w", err)
	}
	return out, nil
}

// GetRuntime loads a single AgentRuntimeConfig by ID.
func (d *DB) GetRuntime(ctx context.Context, id string) (*sdk.AgentRuntimeConfig, error) {
	if d == nil || d.reader == nil {
		return nil, errors.New("storage: db reader is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("%w: empty runtime id", sdk.ErrNotFound)
	}
	row := d.reader.QueryRowContext(ctx, `
		SELECT id, name, kind, preset, command, args_json, env_json, add_dir_flag, enabled, created_at, updated_at
		FROM agent_runtimes
		WHERE id = ?
	`, id)
	cfg, err := scanAgentRuntime(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: runtime %s", sdk.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get runtime %s: %w", id, err)
	}
	return &cfg, nil
}

// UpsertRuntime validates and inserts or updates an AgentRuntimeConfig.
func (d *DB) UpsertRuntime(ctx context.Context, cfg sdk.AgentRuntimeConfig) (*sdk.AgentRuntimeConfig, error) {
	if d == nil || d.writer == nil {
		return nil, errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	cfg.ID = strings.TrimSpace(cfg.ID)
	if cfg.ID == "" {
		cfg.ID = "acp-" + strings.ToLower(NewID())
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		return nil, errors.New("storage: runtime name must not be empty")
	}
	cfg.Kind = strings.TrimSpace(cfg.Kind)
	if cfg.Kind == "" {
		if cfg.ID == sdk.DefaultRuntimeID {
			cfg.Kind = sdk.RuntimeKindNative
		} else {
			cfg.Kind = sdk.RuntimeKindACP
		}
	}
	if cfg.Kind != sdk.RuntimeKindNative && cfg.Kind != sdk.RuntimeKindACP {
		return nil, fmt.Errorf("storage: unsupported runtime kind %q", cfg.Kind)
	}
	if cfg.ID == sdk.DefaultRuntimeID {
		cfg.Kind = sdk.RuntimeKindNative
		cfg.Enabled = true
	}
	cfg.Preset = strings.TrimSpace(cfg.Preset)
	if cfg.Kind == sdk.RuntimeKindACP && cfg.Preset == "" {
		cfg.Preset = "custom"
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	if cfg.Kind == sdk.RuntimeKindACP && cfg.Command == "" {
		return nil, errors.New("storage: acp runtime command must not be empty")
	}
	cfg.AddDirFlag = strings.TrimSpace(cfg.AddDirFlag)
	if cfg.Args == nil {
		cfg.Args = []string{}
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}

	argsJSON, err := marshalStringSlice(cfg.Args)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal runtime args: %w", err)
	}
	envJSON, err := marshalStringMap(cfg.Env)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal runtime env: %w", err)
	}

	now := time.Now().UnixMilli()
	if cfg.CreatedAt == 0 {
		cfg.CreatedAt = now
	}
	cfg.UpdatedAt = now
	enabled := 0
	if cfg.Enabled {
		enabled = 1
	}

	_, err = d.writer.ExecContext(ctx, `
		INSERT INTO agent_runtimes(
			id, name, kind, preset, command, args_json, env_json, add_dir_flag, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			kind = excluded.kind,
			preset = excluded.preset,
			command = excluded.command,
			args_json = excluded.args_json,
			env_json = excluded.env_json,
			add_dir_flag = excluded.add_dir_flag,
			enabled = excluded.enabled,
			updated_at = excluded.updated_at
	`,
		cfg.ID,
		cfg.Name,
		cfg.Kind,
		cfg.Preset,
		cfg.Command,
		argsJSON,
		envJSON,
		cfg.AddDirFlag,
		enabled,
		cfg.CreatedAt,
		cfg.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: upsert runtime %s: %w", cfg.ID, err)
	}
	return d.GetRuntime(ctx, cfg.ID)
}

// DeleteRuntime removes a custom AgentRuntimeConfig. Built-in presets cannot be deleted.
func (d *DB) DeleteRuntime(ctx context.Context, id string) error {
	if d == nil || d.writer == nil {
		return errors.New("storage: db writer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: empty runtime id", sdk.ErrNotFound)
	}
	if IsBuiltinRuntimeID(id) {
		return fmt.Errorf("storage: built-in runtime %q cannot be deleted", id)
	}
	res, err := d.writer.ExecContext(ctx, `DELETE FROM agent_runtimes WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("storage: delete runtime %s: %w", id, err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: delete runtime rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: runtime %s", sdk.ErrNotFound, id)
	}
	return nil
}

type runtimeScanner interface {
	Scan(dest ...any) error
}

func scanAgentRuntime(s runtimeScanner) (sdk.AgentRuntimeConfig, error) {
	var (
		cfg      sdk.AgentRuntimeConfig
		argsJSON string
		envJSON  string
		enabled  int
	)
	if err := s.Scan(
		&cfg.ID,
		&cfg.Name,
		&cfg.Kind,
		&cfg.Preset,
		&cfg.Command,
		&argsJSON,
		&envJSON,
		&cfg.AddDirFlag,
		&enabled,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
	); err != nil {
		return sdk.AgentRuntimeConfig{}, err
	}
	cfg.Enabled = enabled != 0
	cfg.Builtin = IsBuiltinRuntimeID(cfg.ID)
	if strings.TrimSpace(argsJSON) != "" {
		_ = json.Unmarshal([]byte(argsJSON), &cfg.Args)
	}
	if cfg.Args == nil {
		cfg.Args = []string{}
	}
	if strings.TrimSpace(envJSON) != "" {
		_ = json.Unmarshal([]byte(envJSON), &cfg.Env)
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	return cfg, nil
}

func marshalStringSlice(in []string) (string, error) {
	if in == nil {
		in = []string{}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func marshalStringMap(in map[string]string) (string, error) {
	if in == nil {
		in = map[string]string{}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
