// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"context"
	"sync/atomic"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	bananagit_service "gitea.dev/services/bananagit"
)

// registerBananaGitHostingSignOuts reads the portal's sign-outs every few seconds, so signing out of the portal, a
// wiki or BananaChat ends the BananaGit sessions of the same person (services/bananagit/signout.go). It does nothing
// without an authentication source for BananaWiki Hosting. While the portal cannot be reached only the first run
// fails: every failed run of a task is a system notice.
func registerBananaGitHostingSignOuts() {
	var failing atomic.Bool
	RegisterTaskFatal("bananagit_hosting_signouts", &BaseConfig{
		Enabled:    true,
		RunAtStart: true,
		Schedule:   "@every 5s",
	}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		err := bananagit_service.ApplySignOuts(ctx)
		if failing.Swap(err != nil) && err != nil {
			log.Debug("BananaGit: %v", err)
			return nil
		}
		return err
	})
}

// registerBananaGitHostingAccounts carries out what BananaWiki Hosting's administrators ask for on an account's page:
// creating, disconnecting or deleting its user here (services/bananagit/accounts.go). It does nothing unless
// [bananagit] PORTAL_MANAGES_ACCOUNTS is on. As above, only the first failed run is reported.
func registerBananaGitHostingAccounts() {
	var failing atomic.Bool
	RegisterTaskFatal("bananagit_hosting_accounts", &BaseConfig{
		Enabled:    true,
		RunAtStart: true,
		Schedule:   "@every 5s",
	}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		err := bananagit_service.ApplyAccountTasks(ctx)
		if failing.Swap(err != nil) && err != nil {
			log.Debug("BananaGit: %v", err)
			return nil
		}
		return err
	})
}
