// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	"net/http"
	"strings"
	"time"

	"gitea.dev/modules/log"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/web/middleware"
	"gitea.dev/services/context"
)

// Signing out after inactivity, as on BananaWiki Hosting, the wikis and BananaChat: a web session without
// "Remember this device" (a shared or public computer; a BananaWiki Hosting sign-in without "Keep me signed in")
// ends after [bananagit] IDLE_SIGN_OUT_MINUTES (10) without activity. Activity is what a person does: opening a
// page or sending a form themselves (the browser marks those navigations Sec-Fetch-User: ?1), and typing,
// clicking or scrolling, which bananagit/idle.js reports at most once a minute (POST ActivityPath). Requests that
// pages make by themselves (notifications, stopwatches, an automatic reload) leave the clock running; a client
// without Sec-Fetch headers (an old browser) counts every request. Git and API requests, which do not use the
// web session, are not affected.
const (
	// ActivityPath receives idle.js's reports; IdlePath is where an open page goes once nobody used it.
	ActivityPath = "/-/bananagit/activity"
	IdlePath     = "/-/bananagit/idle"

	keyLastActivity = "bananagit_last_activity" // session key: Unix seconds of the last activity recorded
	idleRecordEvery = 30                        // seconds between two writes of the session
	idleGrace       = 75                        // idle.js reports once a minute: what its last report may lag behind
)

// IdleSeconds is how long this browser's session may stay unused, or 0: not signed in with the web session,
// remembered on this device, or switched off.
func IdleSeconds(ctx *context.Context) int64 {
	minutes := setting.BananaGit.IdleSignOutMinutes
	if minutes <= 0 || ctx.Doer == nil || ctx.Session == nil {
		return 0
	}
	if uid, _ := ctx.Session.Get(session.KeyUID).(int64); uid == 0 || uid != ctx.Doer.ID {
		return 0 // basic auth or a token: no browser session to end
	}
	if ctx.GetSiteCookie(setting.CookieRememberName) != "" {
		return 0 // "Remember this device" (or a portal sign-in with "Keep me signed in")
	}
	return int64(minutes) * 60
}

func isActivity(req *http.Request) bool {
	switch strings.TrimPrefix(req.URL.Path, setting.AppSubURL) {
	case IdlePath:
		return false
	case ActivityPath:
		return true
	}
	mode := req.Header.Get("Sec-Fetch-Mode")
	if mode == "" {
		return true
	}
	return mode == "navigate" && req.Header.Get("Sec-Fetch-User") == "?1"
}

func lastActivity(ctx *context.Context) (int64, bool) {
	last, ok := ctx.Session.Get(keyLastActivity).(int64)
	return last, ok
}

// IdleGuard runs on every web request after authentication: it ends a session nobody used for the whole time
// and records the activity of the others.
func IdleGuard(ctx *context.Context) {
	seconds := IdleSeconds(ctx)
	if seconds == 0 {
		return
	}
	now := time.Now().Unix()
	last, ok := lastActivity(ctx)
	if ok && now-last > seconds {
		endIdleSession(ctx)
		return
	}
	if !ok || (isActivity(ctx.Req) && now-last >= idleRecordEvery) {
		if err := ctx.Session.Set(keyLastActivity, now); err != nil {
			log.Error("BananaGit: recording the activity of %s: %v", ctx.Doer.Name, err)
		}
	}
}

// idleNext is the page IdlePath came from (?next=, a path on this site, AppSubURL included), or "".
func idleNext(ctx *context.Context) string {
	next := ctx.FormString("next")
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return ""
	}
	return next
}

// endIdleSession ends the session: the sign-in page says why (a flashed message; the page that went to IdlePath
// gets it in the address instead, ?idle=1).
func endIdleSession(ctx *context.Context) {
	log.Info("BananaGit: ended the session of %s after %d minutes without activity", ctx.Doer.Name, setting.BananaGit.IdleSignOutMinutes)
	back := ""
	if ctx.Req.Method == http.MethodGet {
		back = ctx.Req.URL.RequestURI() // the sign-in page leads back to it
		if strings.TrimPrefix(ctx.Req.URL.Path, setting.AppSubURL) == IdlePath {
			back = idleNext(ctx)
		}
	}
	_ = ctx.Session.Flush()
	_ = ctx.Session.Destroy(ctx.Resp, ctx.Req)
	ctx.Doer, ctx.IsSigned = nil, false
	if back != "" {
		middleware.SetRedirectToCookie(ctx.Resp, back)
	}
	if strings.TrimPrefix(ctx.Req.URL.Path, setting.AppSubURL) == IdlePath {
		ctx.Redirect(setting.AppSubURL + "/user/login?idle=1")
		return
	}
	ctx.Flash.Info(ctx.Tr("bananagit.idle.signed_out", setting.BananaGit.IdleSignOutMinutes))
	ctx.Redirect(setting.AppSubURL + "/user/login")
}

// Activity answers idle.js's reports: IdleGuard has recorded the activity before.
func Activity(ctx *context.Context) {
	ctx.Status(http.StatusNoContent)
}

// IdlePage is where an open page goes once nobody used it (idle.js): the session ends and the sign-in page
// replaces what was on the screen, unless another tab kept the session in use meanwhile.
func IdlePage(ctx *context.Context) {
	next := idleNext(ctx)
	seconds := IdleSeconds(ctx)
	if seconds > 0 {
		if last, ok := lastActivity(ctx); ok && time.Now().Unix()-last < seconds-idleGrace {
			ctx.RedirectToCurrentSite(next)
			return
		}
		endIdleSession(ctx)
		return
	}
	if ctx.Doer != nil {
		ctx.RedirectToCurrentSite(next) // remembered on this device: nothing ends
		return
	}
	ctx.Redirect(setting.AppSubURL + "/user/login")
}
