// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	stdctx "context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	packages_model "gitea.dev/models/packages"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	bananagit_module "gitea.dev/modules/bananagit"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web/middleware"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/auth/source/oauth2/bananawiki"
	"gitea.dev/services/context"
	user_service "gitea.dev/services/user"

	"github.com/markbates/goth"
	"xorm.io/builder"
)

// One sign-in and one sign-out for the suite (BananaWiki Hosting, its wikis, BananaChat, BananaGit):
//
//   - "Keep me signed in" is chosen once, on the portal: an SSO sign-in that asked to stay
//     signed in gets BananaGit's own "Remember this device" cookie (LogInRememberDays), any other one a session
//     that ends with the browser, as before.
//   - Signing out of BananaGit asks the portal to sign the account out everywhere (POST /oauth/signout).
//   - Signing out of the portal, a wiki or another app reaches BananaGit through the portal's list of
//     sign-outs, read every few seconds by the cron task "bananagit_hosting_signouts": the sessions of the linked
//     account that started before the sign-out end at their next request, whether the portal or a password
//     started them, and its "Remember this device" cookies stop working. A session in which an administrator
//     impersonates somebody is the administrator's: only the administrator's own sign-out ends it.
//   - Disconnecting the account here (its own settings, Account links) withdraws the consent on the portal and
//     ends the account's other sessions.
//   - A deleted portal account (reason "deleted") also loses its link: the BananaGit user stays, as an ordinary
//     user. When the hosting administrator chose to delete the accounts in the wikis and apps too
//     ("deleted_everywhere"), the user is deleted the way an administrator deletes one without purging: what it
//     wrote in other people's repositories stays, shown as Ghost. A user who owns repositories or packages or
//     belongs to an organization, and the last administrator, are kept, unlinked; a system notice says why.
//     A user kept without a password is locked: nobody could sign in to it, and its keys and tokens stop (detach).
//     Only a link not made or used after the event is touched (linkNewerThan): a portal restored from an older
//     backup sends its events again, and they must not reach an account linked since.
const (
	// KeySignedInAt is the session key holding when its sign-in happened (Unix seconds), and keySignedInUID whose
	// it was: a session somebody else signs in to starts over.
	KeySignedInAt  = "bananagit_hosting_signed_in_at"
	keySignedInUID = "bananagit_signed_in_uid"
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
// (handleOAuth2SignIn): it marks the session for the sign-out check and, when the portal
// sign-in asked to stay signed in, gives the browser the "Remember this device" cookie. Never while acting.
func AfterHostingSignIn(ctx *context.Context, source *auth_model.Source, u *user_model.User, gothUser goth.User, acting *bananagit_module.Acting) {
	if !IsHostingSource(source) {
		return
	}
	markSignedIn(ctx, u.ID, time.Now().Unix())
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

// AfterRememberedSignIn runs once "Remember this device" restored a session (autoSignIn). The new session of an
// account linked to SSO gets the mark of the sign-in it continues: without it a portal sign-out would only stop
// the cookie from working and leave this session open. tokenExpires is the expiry of the cookie that was used, which
// tells when it was given out: before any sign-out meant for this device, applied already or not.
func AfterRememberedSignIn(ctx *context.Context, u *user_model.User, tokenExpires timeutil.TimeStamp) {
	source, err := HostingSource(ctx)
	if err != nil || source == nil {
		return
	}
	if sub, err := hostingSub(ctx, source, u); err != nil || sub == "" {
		return
	}
	issued := min(int64(tokenExpires)-int64(setting.LogInRememberDays)*timeutil.Day, time.Now().Unix())
	markSignedIn(ctx, u.ID, issued)
}

func markSignedIn(ctx *context.Context, uid, at int64) {
	for key, value := range map[string]int64{KeySignedInAt: at, keySignedInUID: uid} {
		if err := ctx.Session.Set(key, value); err != nil {
			log.Error("BananaGit: marking the session of user %d: %v", uid, err)
		}
	}
}

// signedInAt is when uid signed in to this session, if that is known. A session from before the mark said whose
// it is had it from a portal sign-in only, which was always its user's.
func signedInAt(ctx *context.Context, uid int64) (int64, bool) {
	at, ok := ctx.Session.Get(KeySignedInAt).(int64)
	if owner, has := ctx.Session.Get(keySignedInUID).(int64); has && owner != uid {
		return 0, false
	}
	return at, ok
}

// sessionOwner is who signed in to this browser session: the administrator while impersonating, else the signed-in
// user; 0 without one (a token or basic authentication).
func sessionOwner(ctx *context.Context) int64 {
	if ctx.Doer == nil || ctx.Session == nil {
		return 0
	}
	if uid, _ := ctx.Session.Get(session.KeyUID).(int64); uid == 0 || uid != ctx.Doer.ID {
		return 0
	}
	if admin := auth_service.ImpersonatorUserID(ctx.Session); admin != 0 {
		return admin
	}
	return ctx.Doer.ID
}

// hostingSub is the portal account linked to u through source, or "".
func hostingSub(ctx stdctx.Context, source *auth_model.Source, u *user_model.User) (string, error) {
	link, has, err := db.Get[user_model.ExternalLoginUser](ctx, builder.Eq{"user_id": u.ID, "login_source_id": source.ID})
	if err != nil || !has {
		return "", err
	}
	return link.ExternalID, nil
}

// FromOtherSite tells whether another website led the browser here: a link, a redirect or an image on a page that is
// not BananaGit's. The sign-out route is a plain link and now ends the sessions of the whole suite, so only
// BananaGit's own pages, and an address typed by hand, may use it. A sister site on the same domain counts as
// another one: the pages of hosted wikis are written by their users. Browsers send the header over HTTPS (and to
// localhost); without it the request passes, as before.
func FromOtherSite(req *http.Request) bool {
	site := req.Header.Get("Sec-Fetch-Site")
	return site == "cross-site" || site == "same-site"
}

// SignOutEverywhere runs when u signs out of BananaGit (the sign-out route): an account linked to SSO
// is signed out of the whole suite. Best effort and in the background: signing out never waits for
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

// SignOutGuard runs on every web request after authentication: a session ends when the portal signed out the account
// of whoever signed in to it, after it started. An administrator who is no longer one stops impersonating too.
func SignOutGuard(ctx *context.Context) {
	owner := sessionOwner(ctx)
	if owner == 0 {
		return
	}
	if owner != ctx.Doer.ID {
		admin, err := user_model.GetUserByID(ctx, owner)
		if err != nil || !admin.IsActive || admin.ProhibitLogin || !admin.IsAdmin {
			log.Warn("BananaGit: ended a session impersonating %s: user %d is not an administrator any more", ctx.Doer.Name, owner)
			endSession(ctx)
			ctx.Redirect(setting.AppSubURL + "/")
			return
		}
	}
	signedIn, known := signedInAt(ctx, owner)
	if !known {
		markSignedIn(ctx, owner, time.Now().Unix()) // a password sign-in: this is its first request
		return
	}
	if out := signedOutAt(ctx, owner); out == 0 || out < signedIn {
		return
	}
	log.Info("BananaGit: ended the session of user %d: signed out on BananaWiki Hosting", owner)
	endSession(ctx)
	ctx.Flash.Info(ctx.Tr("bananagit.signout.ended"))
	ctx.Redirect(setting.AppSubURL + "/")
}

func endSession(ctx *context.Context) {
	_ = ctx.Session.Flush()
	_ = ctx.Session.Destroy(ctx.Resp, ctx.Req)
	ctx.DeleteSiteCookie(setting.CookieRememberName)
	middleware.DeleteRedirectToCookie(ctx.Resp)
	ctx.Doer, ctx.IsSigned = nil, false
}

// endSessionsBefore makes the sessions of uid that started at or before unix end at their next request, and its
// "Remember this device" cookies stop working.
func endSessionsBefore(ctx stdctx.Context, uid, unix int64) error {
	if unix > signedOutAt(ctx, uid) {
		if err := user_model.SetUserSetting(ctx, uid, settingSignedOutAt, strconv.FormatInt(unix, 10)); err != nil {
			return err
		}
	}
	return auth_model.DeleteAuthTokensByUserID(ctx, uid)
}

// tellPortalDisconnected withdraws the consent of a disconnected account on the portal. Best effort and in the
// background, as signing out.
func tellPortalDisconnected(source *auth_model.Source, sub string) {
	client, err := signOutClient(source)
	if err != nil {
		log.Warn("BananaGit: telling BananaWiki Hosting about a disconnected account: %v", err)
		return
	}
	go func() {
		ctx, cancel := stdctx.WithTimeout(graceful.GetManager().ShutdownContext(), signOutTimeout)
		defer cancel()
		if err := client.Disconnected(ctx, sub); err != nil {
			log.Warn("BananaGit: telling BananaWiki Hosting about a disconnected account: %v", err)
		}
	}()
}

// BeforeUnlink runs before a user removes one of their account links; what it returns runs once that is done. For a
// BananaWiki Hosting account the consent there goes too, and so do the user's sessions on other devices.
func BeforeUnlink(ctx *context.Context, sourceID int64) (done func()) {
	source, err := auth_model.GetSourceByID(ctx, sourceID)
	if err != nil || !IsHostingSource(source) {
		return func() {}
	}
	sub, err := hostingSub(ctx, source, ctx.Doer)
	if err != nil || sub == "" {
		return func() {}
	}
	return func() {
		tellPortalDisconnected(source, sub)
		now := time.Now().Unix()
		if err := endSessionsBefore(ctx, ctx.Doer.ID, now); err != nil {
			log.Error("BananaGit: ending the other sessions of %s: %v", ctx.Doer.Name, err)
			return
		}
		markSignedIn(ctx, sessionOwner(ctx), now+1) // this one stays
	}
}

// signOut records a portal sign-out of the account linked to sub: its sessions from before it end at their
// next request (SignOutGuard) and its "Remember this device" cookies stop working.
func signOut(ctx stdctx.Context, source *auth_model.Source, sub string, at time.Time) (bool, error) {
	link, has, err := user_model.GetExternalLogin(ctx, source.ID, sub)
	if err != nil || !has {
		return false, err
	}
	// Never later than now: later sessions are not reached.
	return true, endSessionsBefore(ctx, link.UserID, min(at.Unix(), time.Now().Unix()))
}

// rawUnix reads a Unix time stored in a link's raw data (JSON numbers come back as float64).
func rawUnix(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	}
	return 0, false
}

// linkNewerThan reports whether the link was made or used after at: the portal sign-in behind the latest
// sign-in through it (auth_time, stored with the profile at each sign-in) or the moment the Account links page
// made it (bananagit_linked_at). A link with neither is taken to be older.
func linkNewerThan(link *user_model.ExternalLoginUser, at time.Time) bool {
	for _, key := range []string{"auth_time", "bananagit_linked_at"} {
		if unix, ok := rawUnix(link.RawData[key]); ok && unix > at.Unix() {
			return true
		}
	}
	return false
}

func deletionNotice(ctx stdctx.Context, format string, args ...any) {
	log.Info("BananaGit: "+format, args...)
	if err := system_model.CreateNotice(ctx, system_model.NoticeTask, format, args...); err != nil {
		log.Error("CreateNotice: %v", err)
	}
}

// keptBecause says why a user whose portal account was deleted everywhere is kept, unlinked; "" for an error
// that is not one of those.
func keptBecause(err error) string {
	switch {
	case repo_model.IsErrUserOwnRepos(err):
		return "it owns repositories"
	case organization.IsErrUserHasOrgs(err):
		return "it belongs to organizations"
	case packages_model.IsErrUserOwnPackages(err):
		return "it owns packages"
	case user_model.IsErrDeleteLastAdminUser(err):
		return "it is the last administrator"
	}
	return ""
}

// deletedAccount carries out the event of a deleted portal account (bananawiki.ReasonDeleted or
// ReasonDeletedEverywhere) for the user linked to it: the link goes, and the user too when asked and possible.
func deletedAccount(ctx stdctx.Context, source *auth_model.Source, event bananawiki.SignOutEvent) error {
	link, has, err := user_model.GetExternalLogin(ctx, source.ID, event.AccountID)
	if err != nil || !has {
		return err
	}
	if linkNewerThan(link, event.At) {
		return nil // linked again, or signed in, since: the event is older than the link
	}
	u, err := user_model.GetUserByID(ctx, link.UserID)
	if user_model.IsErrUserNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := detach(ctx, source, u); err != nil {
		return err
	}
	locked := util.Iif(u.ProhibitLogin, "; it has no password, so its sign-in is disabled until an administrator sets one and enables it again", "")
	if event.Reason != bananawiki.ReasonDeletedEverywhere {
		deletionNotice(ctx, "BananaWiki Hosting account %s was deleted: BananaGit user %s stays, unlinked%s", event.AccountID, u.Name, locked)
		return nil
	}
	err = user_service.DeleteUser(ctx, u, false)
	if err == nil {
		deletionNotice(ctx, "BananaWiki Hosting account %s was deleted with its accounts: BananaGit user %s was deleted too", event.AccountID, u.Name)
		return nil
	}
	reason := keptBecause(err)
	if reason == "" {
		// Kept rather than retried: one user that cannot be deleted must not hold up everyone's sign-outs.
		log.Error("BananaGit: deleting user %s for BananaWiki Hosting: %v", u.Name, err)
		reason = "it could not be deleted (see the log)"
	}
	deletionNotice(ctx, "BananaWiki Hosting account %s was deleted with its accounts: BananaGit user %s stays, unlinked, because %s%s", event.AccountID, u.Name, reason, locked)
	return nil
}

// ApplySignOuts reads the portal's sign-outs for the SSO source and carries them out (the cron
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
			return fmt.Errorf("reading the sign-outs of SSO: %w", err)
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
			if event.Reason == bananawiki.ReasonDeleted || event.Reason == bananawiki.ReasonDeletedEverywhere {
				if err := deletedAccount(ctx, source, event); err != nil {
					return err
				}
			}
			cursor = max(cursor, event.ID)
		}
		if len(events) == 0 {
			break
		}
		if err := system_model.SaveAppStateContent(ctx, key, strconv.FormatInt(cursor, 10)); err != nil {
			return err
		}
		if !more {
			break
		}
	}
	if ended > 0 {
		log.Info("BananaGit: SSO signed %d account(s) out", ended)
	}
	return nil
}
