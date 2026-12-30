// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/services/auth/source/oauth2"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestAddOauthNeedsThePortalOfABananaWikiSource(t *testing.T) {
	var created *auth_model.Source
	a := &authService{
		initDB: func(ctx context.Context) error { return nil },
		createAuthSource: func(ctx context.Context, source *auth_model.Source) error {
			created = source
			return nil
		},
	}
	run := func(extra ...string) error {
		app := &cli.Command{Flags: microcmdAuthAddOauth().Flags, Action: a.runAddOauth}
		return app.Run(t.Context(), append([]string{"./gitea", "--name", "SSO", "--provider", "bananawiki", "--key", "bwa_key", "--secret", "secret"}, extra...))
	}

	require.ErrorContains(t, run(), "your portal's addresses")
	assert.Nil(t, created)

	require.NoError(t, run("--use-custom-urls", "true", "--custom-auth-url", "https://hosting.example.org/oauth/authorize",
		"--custom-token-url", "https://hosting.example.org/oauth/token", "--custom-profile-url", "https://hosting.example.org/oauth/userinfo"))
	assert.Equal(t, "https://hosting.example.org/oauth/token", created.Cfg.(*oauth2.Source).CustomURLMapping.TokenURL)
}
