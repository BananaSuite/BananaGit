// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	"testing"
	"time"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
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
	source := addHostingSource(t, "https://portal.example/sso/token")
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
	assert.Equal(t, now-600, store.Get(KeyHostingSignedInAt), "the mark is from the sign-in the session continues")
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
	assert.Nil(t, store.Get(KeyHostingSignedInAt))
}
