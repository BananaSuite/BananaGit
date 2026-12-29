// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananawiki

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeepSignedIn(t *testing.T) {
	assert.True(t, KeepSignedIn(map[string]any{"keep_signed_in": true}))
	assert.False(t, KeepSignedIn(map[string]any{"keep_signed_in": false}))
	assert.False(t, KeepSignedIn(map[string]any{"keep_signed_in": "true"}))
	assert.False(t, KeepSignedIn(map[string]any{}))
}

func signOutPortal(t *testing.T, handler http.HandlerFunc) *SignOutClient {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "bwa_client" || pass != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return &SignOutClient{BaseURL: server.URL, ClientID: "bwa_client", ClientSecret: "secret"}
}

func TestSignOutEverywhere(t *testing.T) {
	var got string
	client := signOutPortal(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/sso/signout", r.URL.Path)
		require.NoError(t, r.ParseForm())
		got = r.PostForm.Get("account_id")
		_, _ = w.Write([]byte(`{"ok": true}`))
	})
	require.NoError(t, client.SignOutEverywhere(context.Background(), "acct-1"))
	assert.Equal(t, "acct-1", got)
	assert.Error(t, client.SignOutEverywhere(context.Background(), ""))
	client.ClientSecret = "wrong"
	assert.Error(t, client.SignOutEverywhere(context.Background(), "acct-1"))
}

func TestFetchSignOuts(t *testing.T) {
	client := signOutPortal(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/sso/signouts", r.URL.Path)
		if r.URL.Query().Get("after") == "0" {
			_, _ = w.Write([]byte(`{"events": [{"id": 4, "account_id": "acct-1", "wiki_user_id": "", "reason": "signed_out", "at": "2026-12-18 10:42:07"}], "latest": 4, "more": false}`))
			return
		}
		_, _ = w.Write([]byte(`{"events": [{"id": 2, "account_id": "acct-1", "at": "2026-12-18 10:42:07"}], "latest": 4}`))
	})
	events, latest, more, err := client.Fetch(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, []SignOutEvent{{ID: 4, AccountID: "acct-1", At: time.Date(2026, 12, 18, 10, 42, 7, 0, time.UTC), Reason: "signed_out"}}, events)
	assert.EqualValues(t, 4, latest)
	assert.False(t, more)

	_, _, _, err = client.Fetch(context.Background(), 3) // an event at or before the cursor is refused
	assert.Error(t, err)
}

func TestSignOutsAtTheAddressesFromBeforeTheRename(t *testing.T) {
	var paths []string
	client := signOutPortal(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{"ok": true, "events": [], "latest": 0}`))
	})
	client.Path = LegacyPath
	require.NoError(t, client.SignOutEverywhere(context.Background(), "acct-1"))
	_, _, _, err := client.Fetch(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"POST /oauth/signout", "GET /oauth/signouts"}, paths)
}

func TestFetchSignOutsFromAnOlderPortal(t *testing.T) {
	client := signOutPortal(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	_, _, _, err := client.Fetch(context.Background(), 0)
	assert.ErrorIs(t, err, ErrSignOutsUnsupported)
}

func TestFetchSignOutsOfADeletedAccount(t *testing.T) {
	client := signOutPortal(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"events": [{"id": 1, "account_id": "acct-1", "reason": "deleted_everywhere", "at": "2026-12-18 10:42:07"}, {"id": 2, "account_id": "acct-2", "at": "2026-12-18T10:43:00Z"}], "latest": 2}`))
	})
	events, _, _, err := client.Fetch(context.Background(), 0)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, ReasonDeletedEverywhere, events[0].Reason)
	assert.Empty(t, events[1].Reason, "an older portal sends no reason")
}
