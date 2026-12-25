package kernel

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestSessionDeleteRemovesAttachmentsDirectory(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	sess1, err := svc.Sessions.Create(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "S1"})
	if err != nil {
		t.Fatalf("Create S1: %v", err)
	}
	child, err := svc.Sessions.Create(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeChat,
		ParentSessionID: sess1.ID,
		SubagentRole:    "research",
		Title:           "Child",
	})
	if err != nil {
		t.Fatalf("Create Child: %v", err)
	}
	sess2, err := svc.Sessions.Create(ctx, session.CreateSessionInput{Mode: sdk.SessionModeChat, Title: "S2"})
	if err != nil {
		t.Fatalf("Create S2: %v", err)
	}

	b64 := base64.StdEncoding.EncodeToString([]byte("hello attachment"))
	up1, err := svc.Workspaces.UploadAttachment(ctx, UploadAttachmentInput{
		SessionID:  sess1.ID,
		Filename:   "note1.txt",
		DataBase64: b64,
	})
	if err != nil {
		t.Fatalf("UploadAttachment S1: %v", err)
	}
	upChild, err := svc.Workspaces.UploadAttachment(ctx, UploadAttachmentInput{
		SessionID:  child.ID,
		Filename:   "child.txt",
		DataBase64: b64,
	})
	if err != nil {
		t.Fatalf("UploadAttachment Child: %v", err)
	}
	up2, err := svc.Workspaces.UploadAttachment(ctx, UploadAttachmentInput{
		SessionID:  sess2.ID,
		Filename:   "note2.txt",
		DataBase64: b64,
	})
	if err != nil {
		t.Fatalf("UploadAttachment S2: %v", err)
	}

	// Delete S1 -> S1 and Child attachment dirs MUST be removed; S2 MUST remain intact.
	if err := svc.Sessions.Delete(ctx, sess1.ID); err != nil {
		t.Fatalf("Sessions.Delete(S1): %v", err)
	}
	if _, err := os.Stat(filepath.Dir(up1.Path)); !os.IsNotExist(err) {
		t.Fatalf("expected S1 attachment dir removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(upChild.Path)); !os.IsNotExist(err) {
		t.Fatalf("expected child attachment dir removed, stat err=%v", err)
	}
	if _, err := os.Stat(up2.Path); err != nil {
		t.Fatalf("expected S2 attachment preserved, stat err=%v", err)
	}
}
