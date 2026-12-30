// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2

import (
	"testing"

	"gitea.dev/services/auth/source/oauth2/bananawiki"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostingProviderSuggestsNoPortal(t *testing.T) {
	provider, ok := gothProviders["bananawiki"].(*CustomProvider)
	require.True(t, ok)
	settings := provider.CustomURLSettings()
	for _, address := range []Attribute{settings.AuthURL, settings.TokenURL, settings.ProfileURL} {
		assert.Empty(t, address.Value)
		assert.True(t, address.Available)
		assert.True(t, address.Required)
	}
}

func TestMissingHostingURLs(t *testing.T) {
	own := CustomURLMapping{
		AuthURL:    "https://hosting.example.org/oauth/authorize",
		TokenURL:   "https://hosting.example.org/oauth/token",
		ProfileURL: "https://hosting.example.org/oauth/userinfo",
	}
	assert.False(t, MissingHostingURLs(&Source{Provider: "bananawiki", CustomURLMapping: &own}))
	assert.True(t, MissingHostingURLs(&Source{Provider: "bananawiki"}))
	for _, bad := range []string{"", "hosting.example.org/oauth/token", "ftp://hosting.example.org/oauth/token", "https:///oauth/token"} {
		custom := own
		custom.TokenURL = bad
		assert.True(t, MissingHostingURLs(&Source{Provider: "bananawiki", CustomURLMapping: &custom}), bad)
	}
	assert.False(t, MissingHostingURLs(&Source{Provider: "github"}), "only SSO needs a portal")
}

func TestASourceSavedWithoutURLsKeepsItsPortal(t *testing.T) {
	for _, custom := range []*CustomURLMapping{nil, {}} { // saved with "Use Custom URLs" unticked; the same after "admin auth update-oauth"
		assert.Equal(t, bananawiki.TokenURL, HostingURLs(custom).TokenURL)
		provider, err := gothProviders["bananawiki"].CreateGothProvider("SSO", "https://git.example.org/user/oauth2/SSO/callback",
			&Source{Provider: "bananawiki", ClientID: "id", ClientSecret: "secret", CustomURLMapping: custom})
		require.NoError(t, err)
		session, err := provider.BeginAuth("state")
		require.NoError(t, err)
		address, err := session.GetAuthURL()
		require.NoError(t, err)
		assert.Contains(t, address, bananawiki.AuthURL+"?")
	}
	own := &CustomURLMapping{TokenURL: "https://hosting.example.org/oauth/token"}
	assert.Equal(t, "https://hosting.example.org/oauth/token", HostingURLs(own).TokenURL)
	assert.Empty(t, own.AuthURL, "the source itself is left alone")
}
