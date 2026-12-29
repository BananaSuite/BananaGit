// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/session"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sign-out route is a link and ends the sessions of the whole suite: other websites must not use it.
func TestSignOutLinkOnAnotherSite(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for site, signedOut := range map[string]bool{
		"cross-site": false, "same-site": false, // a hosted wiki is on a sister site
		"same-origin": true, "none": true, "": true, // BananaGit's menu, a typed address, plain HTTP
	} {
		store := session.NewMockMemStore("sign-out-" + site)
		require.NoError(t, store.Set(session.KeyUID, int64(2)))
		ctx, resp := contexttest.MockContext(t, "/user/logout", contexttest.MockContextOption{SessionStore: store})
		ctx.Doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		if site != "" {
			ctx.Req.Header.Set("Sec-Fetch-Site", site)
		}
		SignOut(ctx)
		assert.Equal(t, http.StatusSeeOther, resp.Code, site)
		assert.Equal(t, "/", test.RedirectURL(resp), site)
		assert.Equal(t, signedOut, store.Get(session.KeyUID) == nil, site)
	}
}
