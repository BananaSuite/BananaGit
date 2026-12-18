// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	stdctx "context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	bananagit_module "gitea.dev/modules/bananagit"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/web/middleware"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/auth/source/oauth2/bananawiki"
	"gitea.dev/services/context"

	"github.com/markbates/goth"
	"xorm.io/builder"
)

// One sign-in and one sign-out for the suite (BananaWiki Hosting, its wikis, BananaChat, BananaGit):
//
//   - "Keep me signed in" is chosen once, on the portal: a BananaWiki Hosting sign-in that asked to stay
//     signed in gets BananaGit's own "Remember this device" cookie (LogInRememberDays), any other one a session
//     that ends with the browser, as before.
//   - Signing out of BananaGit asks the portal to sign the account out everywhere (POST /oauth/signout).
//   - Signing out of the portal, a wiki or another app reaches BananaGit through the portal's list of
//     sign-outs, read every minute by the cron task "bananagit_hosting_signouts": the sessions of the linked
//     account that started through BananaWiki Hosting before the sign-out end at their next request, and its
//     "Remember this device" cookies stop working.
const (
	// KeyHostingSignedInAt is the session key holding when a BananaWiki Hosting sign-in happened (Unix seconds).
	KeyHostingSignedInAt = "bananagit_hosting_signed_in_at"
	// settingSignedOutAt is the user setting holding the latest portal sign-out of the account (Unix seconds).
	settingSignedOutAt = "bananagit.hosting_signed_out_at"
	// appStateSignOutCursor is where the id of the last portal sign-out applied is kept, per source.
	appStateSignOutCursor = "bananagit.hosting_signouts_cursor."

	signOutPagesPerRun = 5
	signOutTimeout     = 10 * time.Second
)

func signOutClient(source *auth_model.Source) (*bananawiki.SignOutClient, error) {
	cfg, ok := source.Cfg.(*oauth2.Source)
	if !ok {
		return nil, errors.New("not an OAuth2 source")
	}
	base, err := PortalURL(source)
	if err != nil {
		return nil, err
	}
	return &bananawiki.SignOutClient{BaseURL: base, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret}, nil
}

// AfterHostingSignIn runs once an OAuth2 sign-in of an existing account has its new session
// (handleOAuth2SignIn): it marks a BananaWiki Hosting session for the sign-out check and, when the portal
// sign-in asked to stay signed in, gives the browser the "Remember this device" cookie. Never while acting.
func AfterHostingSignIn(ctx *context.Context, source *auth_model.Source, u *user_model.User, gothUser goth.User, acting *bananagit_module.Acting) {
	if !IsHostingSource(source) {
		return
	}
	if err := ctx.Session.Set(KeyHostingSignedInAt, time.Now().Unix()); err != nil {
		log.Error("BananaGit: marking the BananaWiki Hosting session of %s: %v", u.Name, err)
	}
	if acting != nil || !bananawiki.KeepSignedIn(gothUser.RawData) {
		return
	}
	nt, token, err := auth_service.CreateAuthTokenForUserID(ctx, u.ID)
	if err != nil {
		log.Error("BananaGit: keeping %s signed in: %v", u.Name, err)
		return
	}
	ctx.SetSiteCookie(setting.CookieRememberName, nt.ID+":"+token, setting.LogInRememberDays*timeutil.Day)
}

// hostingSub is the portal account linked to u through source, or "".
func hostingSub(ctx stdctx.Context, source *auth_model.Source, u *user_model.User) (string, error) {
	link, has, err := db.Get[user_model.ExternalLoginUser](ctx, builder.Eq{"user_id": u.ID, "login_source_id": source.ID})
	if err != nil || !has {
		return "", err
	}
	return link.ExternalID, nil
}

// SignOutEverywhere runs when u signs out of BananaGit (the sign-out route): an account linked to BananaWiki
// Hosting is signed out of the whole suite. Best effort and in the background: signing out never waits for
// the portal. Someone acting as the account only leaves.
func SignOutEverywhere(ctx *context.Context, u *user_model.User) {
	if u == nil || IsActing(ctx) {
		return
	}
	source, err := HostingSource(ctx)
	if err != nil || source == nil {
		return
	}
	sub, err := hostingSub(ctx, source, u)
	if err != nil || sub == "" {
		return
	}
	client, err := signOutClient(source)
	if err != nil {
		log.Warn("BananaGit: signing %s out of BananaWiki Hosting: %v", u.Name, err)
		return
	}
	name := u.Name
	go func() {
		ctx, cancel := stdctx.WithTimeout(graceful.GetManager().ShutdownContext(), signOutTimeout)
		defer cancel()
		if err := client.SignOutEverywhere(ctx, sub); err != nil {
			log.Warn("BananaGit: signing %s out of BananaWiki Hosting: %v", name, err)
		}
	}()
}

func signedOutAt(ctx stdctx.Context, uid int64) int64 {
	value, err := user_model.GetUserSetting(ctx, uid, settingSignedOutAt, "0")
	if err != nil {
		log.Error("BananaGit: reading the portal sign-out of user %d: %v", uid, err)
		return 0
	}
	at, _ := strconv.ParseInt(value, 10, 64)
	return at
}

// SignOutGuard runs on every web request after authentication: a session that started through BananaWiki
// Hosting ends when the portal signed the account out after it started.
func SignOutGuard(ctx *context.Context) {
	if ctx.Doer == nil || ctx.Session == nil {
		return
	}
	signedIn, ok := ctx.Session.Get(KeyHostingSignedInAt).(int64)
	if !ok {
		return
	}
	if out := signedOutAt(ctx, ctx.Doer.ID); out == 0 || out < signedIn {
		return
	}
	log.Info("BananaGit: ended the session of %s: signed out on BananaWiki Hosting", ctx.Doer.Name)
	_ = ctx.Session.Flush()
	_ = ctx.Session.Destroy(ctx.Resp, ctx.Req)
	ctx.DeleteSiteCookie(setting.CookieRememberName)
	middleware.DeleteRedirectToCookie(ctx.Resp)
	ctx.Doer, ctx.IsSigned = nil, false
	ctx.Flash.Info(ctx.Tr("bananagit.signout.ended"))
	ctx.Redirect(setting.AppSubURL + "/")
}

// signOut records a portal sign-out of the account linked to sub: its sessions from before it end at their
// next request (SignOutGuard) and its "Remember this device" cookies stop working.
func signOut(ctx stdctx.Context, source *auth_model.Source, sub string, at time.Time) (bool, error) {
	link, has, err := user_model.GetExternalLogin(ctx, source.ID, sub)
	if err != nil || !has {
		return false, err
	}
	unix := min(at.Unix(), time.Now().Unix()) // never later than now: later sessions are not reached
	if unix > signedOutAt(ctx, link.UserID) {
		if err := user_model.SetUserSetting(ctx, link.UserID, settingSignedOutAt, strconv.FormatInt(unix, 10)); err != nil {
			return false, err
		}
	}
	return true, auth_model.DeleteAuthTokensByUserID(ctx, link.UserID)
}

// ApplySignOuts reads the portal's sign-outs for the BananaWiki Hosting source and carries them out (the cron
// task "bananagit_hosting_signouts"). A portal without the list (an older release) is left alone.
func ApplySignOuts(ctx stdctx.Context) error {
	source, err := HostingSource(ctx)
	if err != nil || source == nil {
		return err
	}
	client, err := signOutClient(source)
	if err != nil {
		return err
	}
	key := appStateSignOutCursor + strconv.FormatInt(source.ID, 10)
	stored, err := system_model.GetAppStateContent(ctx, key)
	if err != nil {
		return err
	}
	cursor, _ := strconv.ParseInt(stored, 10, 64)
	ended := 0
	for range signOutPagesPerRun {
		events, latest, more, err := client.Fetch(ctx, cursor)
		if errors.Is(err, bananawiki.ErrSignOutsUnsupported) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the sign-outs of BananaWiki Hosting: %w", err)
		}
		if latest >= 0 && latest < cursor {
			// The portal was restored from an older backup and its ids start over; reading them again only
			// reaches sessions that started before each sign-out.
			cursor = 0
			if err := system_model.SaveAppStateContent(ctx, key, "0"); err != nil {
				return err
			}
			continue
		}
		sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
		for _, event := range events {
			done, err := signOut(ctx, source, event.AccountID, event.At)
			if err != nil {
				return err
			}
			if done {
				ended++
			}
			cursor = max(cursor, event.ID)
		}
		if err := system_model.SaveAppStateContent(ctx, key, strconv.FormatInt(cursor, 10)); err != nil {
			return err
		}
		if !more || len(events) == 0 {
			break
		}
	}
	if ended > 0 {
		log.Info("BananaGit: BananaWiki Hosting signed %d account(s) out", ended)
	}
	return nil
}
