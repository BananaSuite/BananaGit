// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"context"

	user_model "gitea.dev/models/user"
	bananagit_service "gitea.dev/services/bananagit"
)

// registerBananaGitHostingSignOuts reads BananaWiki Hosting's sign-outs every minute, so signing out of the
// portal, a wiki or BananaChat ends the BananaGit sessions of the same person (services/bananagit/signout.go).
// It does nothing without a BananaWiki Hosting authentication source.
func registerBananaGitHostingSignOuts() {
	RegisterTaskFatal("bananagit_hosting_signouts", &BaseConfig{
		Enabled:    true,
		RunAtStart: true,
		Schedule:   "@every 1m",
	}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return bananagit_service.ApplySignOuts(ctx)
	})
}
