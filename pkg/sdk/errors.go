package sdk

import "errors"

var (
	// ErrNotFound indicates a requested entity does not exist.
	ErrNotFound = errors.New("owl: not found")

	// ErrConfigLocked indicates a configuration field is locked by enterprise policy.
	ErrConfigLocked = errors.New("owl: configuration field is locked")

	// ErrApprovalAlreadyResolved indicates an approval record was already handled
	// (e.g., resolved from another synced channel).
	ErrApprovalAlreadyResolved = errors.New("owl: approval already resolved")

	// ErrUnauthorizedOperator indicates the IM user attempting an approval does not
	// match the locally bound owner identity.
	ErrUnauthorizedOperator = errors.New("owl: unauthorized approval operator")

	// ErrBlockedByHook indicates a lifecycle hook intentionally halted execution.
	ErrBlockedByHook = errors.New("owl: blocked by lifecycle hook")

	// ErrProtectedMemoryFile indicates an attempt to directly overwrite protected
	// instruction or core memory files (AGENTS.md / MEMORY.md).
	ErrProtectedMemoryFile = errors.New("owl: direct overwrite of protected memory file is forbidden")

	// ErrSecretNotFound indicates a credential key does not exist in the secret store.
	ErrSecretNotFound = errors.New("owl: secret not found")
)
