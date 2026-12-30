// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package oauth2

import (
	"net/url"

	"gitea.dev/services/auth/source/oauth2/bananawiki"
)

// HostingURLs are the addresses an SSO source uses. A new source has to name its portal (see
// MissingHostingURLs). One saved without addresses, when they were still filled in with the project's own portal,
// keeps that portal.
func HostingURLs(custom *CustomURLMapping) *CustomURLMapping {
	urls := CustomURLMapping{}
	if custom != nil {
		urls = *custom
	}
	if urls.AuthURL == "" {
		urls.AuthURL = bananawiki.AuthURL
	}
	if urls.TokenURL == "" {
		urls.TokenURL = bananawiki.TokenURL
	}
	if urls.ProfileURL == "" {
		urls.ProfileURL = bananawiki.ProfileURL
	}
	return &urls
}

// MissingHostingURLs reports whether an SSO source does not say which portal it signs in with.
func MissingHostingURLs(source *Source) bool {
	if source.Provider != "bananawiki" {
		return false
	}
	if source.CustomURLMapping == nil {
		return true
	}
	for _, address := range []string{source.CustomURLMapping.AuthURL, source.CustomURLMapping.TokenURL, source.CustomURLMapping.ProfileURL} {
		u, err := url.Parse(address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return true
		}
	}
	return false
}
