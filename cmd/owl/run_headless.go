//go:build headless

package main

import (
	"context"

	desktop "github.com/owl-agent/owl/builtin/channel-desktop"
	"github.com/owl-agent/owl/core/kernel"
)

func runDesktop(
	ctx context.Context,
	_ context.CancelFunc,
	k *kernel.Kernel,
	_ *desktop.Adapter,
) error {
	defer func() { _ = k.Close() }()
	return runWebServer(ctx, "127.0.0.1:18420", k)
}
