// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package admin

import (
	"regexp"

	"gitea.dev/models/auth"
	"gitea.dev/modules/templates"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

// The portal compares redirect URIs exactly, and the source name is a path segment of
// the callback: a name that needs escaping ("SSO Auth") gives a URI nobody registers.
var bananaWikiSourceName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// checkBananaWikiSource renders the form again with an error when an SSO source has a name that
// does not fit a redirect URI as it is, or does not name its portal. It reports whether it did.
func checkBananaWikiSource(ctx *context.Context, config *oauth2.Source, form forms.AuthenticationForm, tpl templates.TplName) bool {
	switch {
	case config.Provider == "bananawiki" && !bananaWikiSourceName.MatchString(form.Name):
		ctx.Data["Err_Name"] = true
		ctx.RenderWithErrDeprecated(ctx.Tr("admin.auths.bananawiki_invalid_name"), tpl, form)
	case oauth2.MissingHostingURLs(config):
		ctx.RenderWithErrDeprecated(ctx.Tr("admin.auths.bananawiki_missing_urls"), tpl, form)
	default:
		return false
	}
	return true
}

// showBananaWikiURLs puts the addresses an SSO source uses in its form when it was saved without them.
func showBananaWikiURLs(source *auth.Source) {
	if cfg, ok := source.Cfg.(*oauth2.Source); ok && cfg.Provider == "bananawiki" {
		cfg.CustomURLMapping = oauth2.HostingURLs(cfg.CustomURLMapping)
	}
}
