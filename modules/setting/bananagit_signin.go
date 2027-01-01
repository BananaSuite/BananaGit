// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// BananaGit: the [bananagit] section. SIGNIN_MODE = hosting makes the BananaWiki Hosting OAuth2 source the only
// way to sign in on the web; WIKI_URL and CHAT_URL are links to the other BananaSuite apps on the home page;
// ALLOW_ACTING_ADMINS, HOSTING_SKIPS_LOCAL_2FA and PORTAL_LOOKUP_TOKEN belong to the sign-in batch
// (bananagit/docs/bananawiki-hosting-login.md); PORTAL_MANAGES_ACCOUNTS lets the portal's administrators create,
// disconnect and delete accounts here; IDLE_SIGN_OUT_MINUTES ends web sessions without "Remember this
// device" after that many minutes without activity (0: never).

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"gitea.dev/modules/log"
)

const (
	SignInModeBoth    = "both"    // Gitea's own sign-in methods, as configured in [service] and [openid]
	SignInModeHosting = "hosting" // only the BananaWiki Hosting OAuth2 source

	defaultSignInName = "SSO"
	formerSourceName  = "E-PEEL"
	maxSignInName     = 40
)

var BananaGit = struct {
	SignInMode string
	SignInName string // what signing in with BananaWiki Hosting is called; empty: see HostingSignInName
	WikiURL    string
	ChatURL    string

	AllowActingAdmins     bool   // accept sign-ins of hosting administrators acting as an account ("act" in userinfo)
	HostingSkipsLocal2FA  bool   // sign-ins through the SSO source skip BananaGit's own two-step check
	PortalLookupToken     string // portal API token (scope accounts:lookup) for the Account links tool; empty: manual sub only
	PortalManagesAccounts bool   // the portal's administrators may create, disconnect and delete accounts here
	IdleSignOutMinutes    int    // a web session without "Remember this device" ends after this many idle minutes; 0: never
}{
	SignInMode:           SignInModeBoth,
	AllowActingAdmins:    true,
	HostingSkipsLocal2FA: true,
	IdleSignOutMinutes:   10,
}

// loadBananaGitFrom runs at the end of loadServiceFrom, so that SIGNIN_MODE overrides [service] and [openid].
func loadBananaGitFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("bananagit")
	mode := strings.ToLower(strings.TrimSpace(sec.Key("SIGNIN_MODE").MustString(SignInModeBoth)))
	if mode != SignInModeBoth && mode != SignInModeHosting {
		LogStartupProblem(1, log.ERROR, "[bananagit] SIGNIN_MODE = %q is not valid (both or hosting), using both", mode)
		mode = SignInModeBoth
	}
	BananaGit.SignInMode = mode
	BananaGit.SignInName = strings.TrimSpace(sec.Key("SIGNIN_NAME").String())
	if name := BananaGit.SignInName; utf8.RuneCountInString(name) > maxSignInName || strings.ContainsFunc(name, unicode.IsControl) {
		LogStartupProblem(1, log.ERROR, "[bananagit] SIGNIN_NAME must be at most %d characters on one line, it is ignored", maxSignInName)
		BananaGit.SignInName = ""
	}
	BananaGit.WikiURL = bananaGitAppURL(sec, "WIKI_URL")
	BananaGit.ChatURL = bananaGitAppURL(sec, "CHAT_URL")
	BananaGit.AllowActingAdmins = sec.Key("ALLOW_ACTING_ADMINS").MustBool(true)
	BananaGit.HostingSkipsLocal2FA = sec.Key("HOSTING_SKIPS_LOCAL_2FA").MustBool(true)
	BananaGit.PortalLookupToken = strings.TrimSpace(loadSecret(sec, "PORTAL_LOOKUP_TOKEN_URI", "PORTAL_LOOKUP_TOKEN"))
	BananaGit.PortalManagesAccounts = sec.Key("PORTAL_MANAGES_ACCOUNTS").MustBool(false)
	BananaGit.IdleSignOutMinutes = min(max(sec.Key("IDLE_SIGN_OUT_MINUTES").MustInt(10), 0), 1440)

	if mode != SignInModeHosting {
		return
	}
	Service.EnablePasswordSignInForm = false
	Service.EnablePasskeyAuth = false
	Service.EnableOpenIDSignIn = false
	Service.EnableOpenIDSignUp = false
	Service.EnableAutoOAuth2Redirect = false // show the sign-in page with its button, not a silent redirect

	if !InstallLock {
		return
	}
	// DISABLE_REGISTRATION = true is a choice (accounts by administrators only): their owners connect them at the first sign-in
	if !Service.DisableRegistration && !Service.AllowOnlyExternalRegistration {
		LogStartupProblem(1, log.WARN, "[bananagit] SIGNIN_MODE = hosting, but the local sign-up page still creates password accounts: set [service] ALLOW_ONLY_EXTERNAL_REGISTRATION = true")
	}
}

// HostingSignInName is what signing in through a BananaWiki Hosting source is called ("Sign in with SSO"): SIGNIN_NAME,
// or else the source's own name. A source that still has the name suggested before SSO is shown as SSO. It keeps its
// real name, which is part of the redirect URI registered on the portal.
func HostingSignInName(sourceName string) string {
	switch {
	case BananaGit.SignInName != "":
		return BananaGit.SignInName
	case sourceName == formerSourceName:
		return defaultSignInName
	}
	return sourceName
}

// bananaGitAppURL reads an absolute http(s) URL; anything else is reported and left out.
func bananaGitAppURL(sec ConfigSection, key string) string {
	s := strings.TrimSpace(sec.Key(key).String())
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		LogStartupProblem(1, log.ERROR, "[bananagit] %s = %q is not an http(s) URL, the link is hidden", key, s)
		return ""
	}
	return s
}
