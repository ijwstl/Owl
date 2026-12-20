package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestUsersLocalSeedAndRemoteUpsert(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "users.db")

	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	local, err := db.GetLocalUser(ctx)
	if err != nil {
		t.Fatalf("GetLocalUser: %v", err)
	}
	if !strings.HasPrefix(local.UserID, "local_") || !local.IsLocal || local.AuthProvider != "local" {
		t.Fatalf("unexpected seeded local user: %+v", local)
	}

	// Update local display name and department.
	updated, err := db.UpsertLocalUser(ctx, sdk.UserProfile{
		UserID:      local.UserID,
		UserName:    "wangqi",
		DisplayName: "王同学",
		Department:  "交易研发部",
		Email:       "wangqi@example.com",
	})
	if err != nil {
		t.Fatalf("UpsertLocalUser: %v", err)
	}
	if updated.DisplayName != "王同学" || updated.Department != "交易研发部" || !updated.IsLocal {
		t.Fatalf("unexpected updated local user: %+v", updated)
	}

	// Upserting remote user with same ID must not overwrite local profile or clear is_local.
	if _, err := db.UpsertRemoteUser(ctx, sdk.UserProfile{
		UserID:      local.UserID,
		UserName:    "spoofed",
		DisplayName: "Spoofed",
	}); err != nil {
		t.Fatalf("UpsertRemoteUser same id: %v", err)
	}
	reloaded, err := db.GetLocalUser(ctx)
	if err != nil {
		t.Fatalf("GetLocalUser reloaded: %v", err)
	}
	if reloaded.DisplayName != "王同学" || !reloaded.IsLocal {
		t.Fatalf("remote upsert unexpectedly overwrote local user: %+v", reloaded)
	}

	// Upsert a distinct remote colleague.
	colleague, err := db.UpsertRemoteUser(ctx, sdk.UserProfile{
		UserID:       "emp_2048",
		AuthProvider: "oidc",
		UserName:     "lisi",
		DisplayName:  "李同学",
		Department:   "前端平台组",
	})
	if err != nil {
		t.Fatalf("UpsertRemoteUser colleague: %v", err)
	}
	if colleague.IsLocal || colleague.UserName != "lisi" || colleague.AuthProvider != "oidc" {
		t.Fatalf("unexpected colleague user: %+v", colleague)
	}
}
