// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/auth/source/oauth2/bananawiki"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinkNewerThan(t *testing.T) {
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	before, after := float64(at.Unix()-60), float64(at.Unix()+60)
	assert.False(t, linkNewerThan(&user_model.ExternalLoginUser{}, at), "a link without times is older")
	assert.False(t, linkNewerThan(&user_model.ExternalLoginUser{RawData: map[string]any{"auth_time": before}}, at))
	assert.True(t, linkNewerThan(&user_model.ExternalLoginUser{RawData: map[string]any{"auth_time": after}}, at))
	assert.True(t, linkNewerThan(&user_model.ExternalLoginUser{RawData: map[string]any{"bananagit_linked_at": at.Unix() + 1}}, at))
	assert.False(t, linkNewerThan(&user_model.ExternalLoginUser{RawData: map[string]any{"auth_time": "soon"}}, at))
}

func TestDeletedPortalAccounts(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	source := addHostingSource(t, "https://portal.example/oauth/token")
	ctx := t.Context()
	at := time.Now().Add(-time.Minute)
	event := func(sub, reason string, when time.Time) bananawiki.SignOutEvent {
		return bananawiki.SignOutEvent{ID: 1, AccountID: sub, At: when, Reason: reason}
	}

	// Deleted, its accounts kept: user8 stays, unlinked.
	link(t, source, 8, "acct-8")
	require.NoError(t, deletedAccount(ctx, source, event("acct-8", bananawiki.ReasonDeleted, at)))
	assert.Nil(t, linkOf(t, source, "acct-8"))
	unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8})

	// A link made after the event is left alone.
	require.NoError(t, user_model.LinkExternalToUser(ctx, &user_model.User{ID: 8}, &user_model.ExternalLoginUser{
		ExternalID: "acct-8-again", UserID: 8, LoginSourceID: source.ID, Provider: source.Name,
		RawData: map[string]any{"bananagit_linked_at": at.Unix() + 30},
	}))
	require.NoError(t, deletedAccount(ctx, source, event("acct-8-again", bananawiki.ReasonDeletedEverywhere, at)))
	assert.NotNil(t, linkOf(t, source, "acct-8-again"))
	unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8})

	// Deleted with its accounts: user8 (no repositories, no organizations) is deleted.
	require.NoError(t, deletedAccount(ctx, source, event("acct-8-again", bananawiki.ReasonDeletedEverywhere, at.Add(time.Minute))))
	unittest.AssertNotExistsBean(t, &user_model.User{ID: 8})
	assert.Nil(t, linkOf(t, source, "acct-8-again"))

	// user2 owns repositories: kept, unlinked.
	link(t, source, 2, "acct-2")
	require.NoError(t, deletedAccount(ctx, source, event("acct-2", bananawiki.ReasonDeletedEverywhere, at)))
	assert.Nil(t, linkOf(t, source, "acct-2"))
	unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	// An account linked to nobody here: nothing to do.
	require.NoError(t, deletedAccount(ctx, source, event("acct-unknown", bananawiki.ReasonDeletedEverywhere, at)))
}

func TestSignOutReachesRestoredSessions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	source := addHostingSource(t, "https://portal.example/oauth/token")
	link(t, source, 8, "acct-8")
	now := time.Now().Unix()

	// restore is a browser that comes back with the "Remember this device" cookie given out at issued.
	restore := func(uid, issued int64) (*context.Context, *memStore) {
		store := newMemStore(map[string]any{session.KeyUID: uid})
		ctx, _ := contexttest.MockContext(t, "/", contexttest.MockContextOption{SessionStore: store})
		ctx.Doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid})
		AfterRememberedSignIn(ctx, ctx.Doer, timeutil.TimeStamp(issued+int64(setting.LogInRememberDays)*timeutil.Day))
		return ctx, store
	}

	ctx, store := restore(8, now-600)
	assert.Equal(t, now-600, store.Get(KeySignedInAt), "the mark is from the sign-in the session continues")
	SignOutGuard(ctx)
	assert.False(t, store.destroyed)

	// The account signed out everywhere before the browser came back, and that is only read now.
	_, err := signOut(t.Context(), source, "acct-8", time.Unix(now-300, 0))
	require.NoError(t, err)
	SignOutGuard(ctx)
	assert.True(t, store.destroyed)

	// Signed in again since: that cookie, and the session it restores, stay.
	ctx, store = restore(8, now-60)
	SignOutGuard(ctx)
	assert.False(t, store.destroyed)

	// An account that is not linked is BananaGit's own business.
	_, store = restore(2, now-600)
	assert.Nil(t, store.Get(KeySignedInAt))
}

// webSession is a request in the browser session of uid, which holds values beside it.
func webSession(t *testing.T, uid int64, values map[string]any) (*context.Context, *memStore) {
	store := newMemStore(map[string]any{session.KeyUID: uid})
	for k, v := range values {
		require.NoError(t, store.Set(k, v))
	}
	ctx, _ := contexttest.MockContext(t, "/", contexttest.MockContextOption{SessionStore: store})
	ctx.Doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid})
	return ctx, store
}

func TestSignOutReachesPasswordSessions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	source := addHostingSource(t, "https://portal.example/oauth/token")
	link(t, source, 8, "acct-8")

	ctx, store := webSession(t, 8, nil)
	SignOutGuard(ctx) // the first request of a password sign-in says when it began
	began, ok := store.Get(KeySignedInAt).(int64)
	require.True(t, ok)
	other, otherStore := webSession(t, 2, nil)
	SignOutGuard(other)

	_, err := signOut(t.Context(), source, "acct-8", time.Unix(began-1, 0))
	require.NoError(t, err)
	SignOutGuard(ctx)
	assert.False(t, store.destroyed, "signed in after that sign-out")

	_, err = signOut(t.Context(), source, "acct-8", time.Unix(began, 0))
	require.NoError(t, err)
	SignOutGuard(ctx)
	assert.True(t, store.destroyed)
	SignOutGuard(other)
	assert.False(t, otherStore.destroyed, "an account that is not connected is not concerned")

	// The same browser session, signed in to by somebody else: their sign-in starts now.
	ctx, store = webSession(t, 8, map[string]any{KeySignedInAt: began - 600, keySignedInUID: int64(2)})
	SignOutGuard(ctx)
	assert.False(t, store.destroyed)
	assert.Equal(t, int64(8), store.Get(keySignedInUID))

	// A token or basic authentication has no session to end or to mark.
	ctx, store = webSession(t, 8, nil)
	require.NoError(t, store.Delete(session.KeyUID))
	SignOutGuard(ctx)
	assert.Nil(t, store.Get(KeySignedInAt))
}

func TestImpersonationIsTheAdministratorsSession(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	source := addHostingSource(t, "https://portal.example/oauth/token")
	link(t, source, 1, "acct-admin")
	link(t, source, 8, "acct-8")
	now := time.Now().Unix()

	// impersonate is an administrator (user1) who signed in ten minutes ago and now impersonates user8.
	impersonate := func(values map[string]any) (*context.Context, *memStore) {
		ctx, store := webSession(t, 1, values)
		target := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8})
		require.NoError(t, auth_service.ImpersonateUser(store, target))
		ctx.Doer = target
		return ctx, store
	}
	for name, values := range map[string]map[string]any{
		"signed in through the portal":                 {KeySignedInAt: now - 600, keySignedInUID: int64(1)},
		"signed in through the portal, before 1.9.8":   {KeySignedInAt: now - 600},
		"signed in with a password and not seen since": nil,
	} {
		_, err := signOut(t.Context(), source, "acct-8", time.Unix(now-300, 0))
		require.NoError(t, err)
		ctx, store := impersonate(values)
		SignOutGuard(ctx)
		assert.False(t, store.destroyed, "%s: the sign-out of the impersonated user is not the administrator's", name)
		SignOutGuard(ctx)
		assert.False(t, store.destroyed, name)
	}

	ctx, store := impersonate(map[string]any{KeySignedInAt: now - 600, keySignedInUID: int64(1)})
	_, err := signOut(t.Context(), source, "acct-admin", time.Unix(now-300, 0))
	require.NoError(t, err)
	SignOutGuard(ctx)
	assert.True(t, store.destroyed, "the administrator signed out")

	ctx, store = impersonate(map[string]any{KeySignedInAt: now, keySignedInUID: int64(1)})
	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 1, IsAdmin: false}, "is_admin"))
	SignOutGuard(ctx)
	assert.True(t, store.destroyed, "not an administrator any more")
}

func TestDisconnecting(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	asked := make(chan string, 4)
	portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Method + " " + r.URL.Path + " " + r.PostFormValue("account_id")
		w.WriteHeader(http.StatusForbidden) // a portal that does not know this yet
	}))
	defer portal.Close()
	source := addHostingSource(t, portal.URL+"/oauth/token")
	link(t, source, 8, "acct-8")
	past := time.Now().Unix() - 60

	here, hereStore := webSession(t, 8, map[string]any{KeySignedInAt: past, keySignedInUID: int64(8)})
	elsewhere, elsewhereStore := webSession(t, 8, map[string]any{KeySignedInAt: past, keySignedInUID: int64(8)})
	done := BeforeUnlink(here, source.ID)
	assert.Empty(t, asked, "nothing happens before the link is gone")
	_, err := user_model.RemoveAccountLink(t.Context(), here.Doer, source.ID)
	require.NoError(t, err)
	done()
	assert.Equal(t, "POST /oauth/unlink acct-8", <-asked)
	SignOutGuard(here)
	assert.False(t, hereStore.destroyed)
	SignOutGuard(elsewhere)
	assert.True(t, elsewhereStore.destroyed)

	// Another source, or no link: nothing to tell.
	BeforeUnlink(here, source.ID)()
	BeforeUnlink(here, 999)()
	assert.Empty(t, asked)

	// An administrator unlinks somebody: their sessions end too.
	link(t, source, 8, "acct-8")
	ctx, store := webSession(t, 8, map[string]any{KeySignedInAt: past, keySignedInUID: int64(8)})
	_, err = Unlink(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1}), source, 8)
	require.NoError(t, err)
	assert.Equal(t, "POST /oauth/unlink acct-8", <-asked)
	SignOutGuard(ctx)
	assert.True(t, store.destroyed)
}
