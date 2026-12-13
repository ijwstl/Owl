# Enterprise Custom Extensions (`custom/`)

This directory is reserved exclusively for enterprise white-label customizations (such as internal SSO `AuthProvider`, custom `CredentialResolver`, remote `ConfigLoader`, private Skill/MCP marketplace plugins, and enterprise SIEM `AuditSink`).

Keep all custom code inside `custom/` and depend only on `github.com/owl-agent/owl/pkg/sdk` so upstream Owl updates merge cleanly without conflicts.
