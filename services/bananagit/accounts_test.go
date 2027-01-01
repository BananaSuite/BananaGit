// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/auth/source/oauth2/bananawiki"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// taskPortal is the portal's list of account tasks.
type taskPortal struct {
	*httptest.Server
	status  int
	asked   int
	tasks   []map[string]any
	answers map[string]*bananawiki.AccountTaskAnswer
}

func newTaskPortal(t *testing.T) *taskPortal {
	p := &taskPortal{status: http.StatusOK, answers: map[string]*bananawiki.AccountTaskAnswer{}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		assert.Equal(t, "bwa_x:s", id+":"+secret)
		if r.Method == http.MethodGet {
			assert.Equal(t, bananawiki.AccountTasksPath, r.URL.Path)
			assert.Equal(t, "email", r.URL.Query().Get("scope"))
			p.asked++
			w.WriteHeader(p.status)
			_ = json.NewEncoder(w).Encode(map[string]any{"tasks": p.tasks})
			return
		}
		answer := &bananawiki.AccountTaskAnswer{}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(answer))
		p.answers[strings.TrimPrefix(r.URL.Path, bananawiki.AccountTasksPath+"/")] = answer
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	t.Cleanup(p.Close)
	return p
}

// run hands BananaGit one task and returns the answer.
func (p *taskPortal) run(t *testing.T, action, account string, extra map[string]any) *bananawiki.AccountTaskAnswer {
	id := len(p.answers) + 1
	task := map[string]any{"id": id, "action": action, "account_id": account, "portal_username": "jane", "username": "jane"}
	for k, v := range extra {
		task[k] = v
	}
	p.tasks = []map[string]any{task}
	require.NoError(t, ApplyAccountTasks(t.Context()))
	answer := p.answers[strconv.Itoa(id)]
	require.NotNil(t, answer)
	return answer
}

func setUpTasks(t *testing.T) (*taskPortal, *auth_model.Source) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Cleanup(test.MockVariableValue(&setting.BananaGit.PortalManagesAccounts, true))
	t.Cleanup(test.MockVariableValue(&setting.Service.NoReplyAddress, "noreply.example.org"))
	p := newTaskPortal(t)
	return p, addHostingSource(t, p.URL+"/oauth/token")
}

func TestPortalCreatesAccounts(t *testing.T) {
	p, source := setUpTasks(t)
	defer test.MockVariableValue(&setting.Service.DisableRegistration, true)()

	answer := p.run(t, "create", "acct-jane", map[string]any{"username": "jane.git", "email": "jane@example.org"})
	assert.Equal(t, "done", answer.Status)
	assert.False(t, answer.Existing)
	require.NotNil(t, answer.User)
	assert.Equal(t, "jane.git", answer.User.Username)
	assert.False(t, answer.User.HasPassword)
	assert.False(t, answer.User.IsAdmin)
	assert.Empty(t, answer.User.Blocker)
	assert.NotEmpty(t, answer.User.LinkedAt)

	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "jane.git"})
	assert.Equal(t, "jane@example.org", u.Email)
	assert.True(t, u.IsActive)
	assert.False(t, u.IsPasswordSet())
	assert.True(t, IsSSOOnly(t.Context(), u))
	found, has, err := user_model.GetIndividualUserByLoginSource(t.Context(), auth_model.OAuth2, source.ID, "acct-jane")
	require.NoError(t, err)
	require.True(t, has, "the SSO sign-in finds it")
	assert.Equal(t, u.ID, found.ID)
	_, _, err = auth_service.UserSignIn(t.Context(), "jane.git", "")
	require.Error(t, err)

	// The answer got lost: told again, it is the same user, and a second one is never made.
	answer = p.run(t, "create", "acct-jane", map[string]any{"username": "other"})
	assert.Equal(t, "done", answer.Status)
	assert.False(t, answer.Existing)
	assert.Equal(t, "jane.git", answer.User.Username)
	unittest.AssertNotExistsBean(t, &user_model.User{LowerName: "other"})

	// A portal account that is linked already keeps its user.
	link(t, source, 8, "acct-8")
	answer = p.run(t, "create", "acct-8", nil)
	assert.True(t, answer.Existing)
	assert.Equal(t, "user8", answer.User.Username)

	// An administrator here gives it a password: an ordinary account from then on.
	require.NoError(t, u.SetPassword("a brand new passphrase 42"))
	assert.False(t, IsSSOOnly(t.Context(), u))
}

func TestPortalNamesAndAddresses(t *testing.T) {
	p, source := setUpTasks(t)

	answer := p.run(t, "create", "acct-a", map[string]any{"username": "User2"})
	assert.Equal(t, "refused", answer.Status)
	assert.Equal(t, bananawiki.RefusedNameTaken, answer.Reason)
	assert.Equal(t, "User22", answer.Suggestion)
	assert.Nil(t, answer.User)
	assert.Nil(t, linkOf(t, source, "acct-a"), "a user that exists is never linked by its name")

	answer = p.run(t, "create", "acct-a", map[string]any{"username": "explore"})
	assert.Equal(t, bananawiki.RefusedNameInvalid, answer.Reason, "a reserved name")
	assert.Equal(t, "explore2", answer.Suggestion)
	answer = p.run(t, "create", "acct-a", map[string]any{"username": "_jane_"})
	assert.Equal(t, bananawiki.RefusedNameInvalid, answer.Reason)
	assert.Equal(t, "jane", answer.Suggestion)

	// A similar name will do; somebody else's address is never taken over.
	answer = p.run(t, "create", "acct-a", map[string]any{"username": "user2", "similar": true, "email": "user2@example.com"})
	assert.Equal(t, "done", answer.Status)
	assert.Equal(t, "user22", answer.User.Username)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "user22"})
	assert.Equal(t, "user22@"+setting.Service.NoReplyAddress, u.Email)
	assert.Equal(t, user_model.EmailNotificationsDisabled, u.EmailNotificationsPreference)
}

func TestPortalEndsAccounts(t *testing.T) {
	p, source := setUpTasks(t)
	created := p.run(t, "create", "acct-jane", nil).User

	// Only the user the portal shows.
	answer := p.run(t, "unlink", "acct-jane", map[string]any{"user_id": "2"})
	assert.Equal(t, bananawiki.RefusedNotLinked, answer.Reason)
	assert.Equal(t, created.ID, answer.User.ID)

	// Disconnected, a user without a password is locked and no longer signs in through SSO.
	answer = p.run(t, "unlink", "acct-jane", map[string]any{"user_id": created.ID})
	assert.Equal(t, "done", answer.Status)
	assert.Nil(t, answer.User)
	u := unittest.AssertExistsAndLoadBean(t, &user_model.User{LowerName: "jane"})
	assert.True(t, u.ProhibitLogin)
	assert.True(t, u.IsLocal())
	assert.Empty(t, u.LoginName)
	found, err := linkedUser(t.Context(), source, "acct-jane")
	require.NoError(t, err)
	assert.Nil(t, found)

	// One with a password goes on as an ordinary user.
	link(t, source, 8, "acct-8")
	answer = p.run(t, "unlink", "acct-8", map[string]any{"user_id": "8"})
	assert.Equal(t, "done", answer.Status)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8}).ProhibitLogin)

	// Deleted, and told twice.
	link(t, source, 8, "acct-8")
	for range 2 {
		answer = p.run(t, "delete", "acct-8", map[string]any{"user_id": "8"})
		assert.Equal(t, "done", answer.Status)
		unittest.AssertNotExistsBean(t, &user_model.User{ID: 8})
	}

	// user2 owns repositories: nothing changes, and a check says so before anybody tries.
	link(t, source, 2, "acct-2")
	answer = p.run(t, "delete", "acct-2", map[string]any{"user_id": "2"})
	assert.Equal(t, "refused", answer.Status)
	assert.Equal(t, bananawiki.RefusedOwnsRepos, answer.Reason)
	assert.NotNil(t, linkOf(t, source, "acct-2"))
	assert.Equal(t, bananawiki.RefusedOwnsRepos, p.run(t, "check", "acct-2", nil).User.Blocker)
	assert.Nil(t, p.run(t, "check", "acct-nobody", nil).User)

	// user1 is the last administrator.
	link(t, source, 1, "acct-1")
	answer = p.run(t, "delete", "acct-1", map[string]any{"user_id": "1"})
	assert.Equal(t, bananawiki.RefusedLastAdmin, answer.Reason)
}

func TestPortalTasksNeedConsentHere(t *testing.T) {
	p, _ := setUpTasks(t)
	p.tasks = []map[string]any{{"id": 1, "action": "create", "account_id": "acct-jane", "username": "jane"}}
	func() {
		defer test.MockVariableValue(&setting.BananaGit.PortalManagesAccounts, false)()
		require.NoError(t, ApplyAccountTasks(t.Context()))
	}()
	assert.Zero(t, p.asked, "the portal is not even asked")

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		p.status = status
		require.NoError(t, ApplyAccountTasks(t.Context()), "not switched on at the portal, or an older one")
	}
	p.status = http.StatusInternalServerError
	require.Error(t, ApplyAccountTasks(t.Context()))

	p.status = http.StatusOK
	p.tasks = []map[string]any{{"id": 1, "action": "promote", "account_id": "acct-jane"}, {"id": 2, "action": "check", "account_id": "a b"}}
	require.NoError(t, ApplyAccountTasks(t.Context()))
	assert.Empty(t, p.answers, "what is not well formed is left alone")
	unittest.AssertNotExistsBean(t, &user_model.User{LowerName: "jane"})
}
