// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	stdctx "context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	packages_model "gitea.dev/models/packages"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/auth/source/oauth2/bananawiki"
	"gitea.dev/services/externalaccount"
	user_service "gitea.dev/services/user"

	"github.com/markbates/goth"
)

// Accounts BananaWiki Hosting's administrators manage here ([bananagit] PORTAL_MANAGES_ACCOUNTS, off by default): on
// an account's page on the portal they create its BananaGit user, disconnect it or delete it. The portal keeps a list
// of tasks, which the cron task "bananagit_hosting_accounts" reads every few seconds with the source's client
// credentials and answers; nothing listens for the portal here.
//
//   - A user created this way is an ordinary user (never an administrator) without a password, as one made at a first
//     SSO sign-in. The setting settingSSOOnly marks it: its holder can neither set a password nor have one reset by
//     email (IsSSOOnly), so a mailbox or a borrowed session never leads around the portal and its two-step check.
//     An administrator here who sets a password makes it an ordinary account.
//   - An existing user is never linked by its name: that takes its password, or the Account links page.
//   - Disconnecting, and a deleted portal account, leave the user without a way in when it has no password. It is then
//     locked ("Disable sign-in"), which also stops its SSH keys and access tokens, until an administrator decides.
//   - Deleting follows the site administration without purging: a user with repositories, organizations or packages,
//     and the last administrator, stay as they are, still linked, and the portal says why.
//   - A task may be listed again when its answer got lost: doing it twice changes nothing.
const settingSSOOnly = "bananagit.sso_only"

// IsSSOOnly reports whether u was created from the portal and still has no password: only SSO (or what its
// administrator set up) lets it in, and its holder cannot give it one.
func IsSSOOnly(ctx stdctx.Context, u *user_model.User) bool {
	if u == nil || u.IsPasswordSet() {
		return false
	}
	value, err := user_model.GetUserSetting(ctx, u.ID, settingSSOOnly, "")
	if err != nil {
		log.Error("BananaGit: reading whether %s has no password: %v", u.Name, err)
		return true // refuse a password rather than open a second way in
	}
	return value == "1"
}

// linkedUser is the user the portal account sub signs in to, or nil.
func linkedUser(ctx stdctx.Context, source *auth_model.Source, sub string) (*user_model.User, error) {
	u, has, err := user_model.GetIndividualUserByLoginSource(ctx, auth_model.OAuth2, source.ID, sub)
	if err != nil || has {
		return u, err
	}
	link, has, err := user_model.GetExternalLogin(ctx, source.ID, sub)
	if err != nil || !has {
		return nil, err
	}
	u, err = user_model.GetUserByID(ctx, link.UserID)
	if user_model.IsErrUserNotExist(err) {
		return nil, nil //nolint:nilnil // a link to a user that is gone is no link
	}
	return u, err
}

// detach takes u's link to source away. A user made through SSO becomes a local one; without a password nobody could
// sign in to it, so it is locked until an administrator gives it one or links it again.
func detach(ctx stdctx.Context, source *auth_model.Source, u *user_model.User) error {
	return db.WithTx(ctx, func(ctx stdctx.Context) error {
		if _, err := db.GetEngine(ctx).Where("user_id = ? AND login_source_id = ?", u.ID, source.ID).Delete(new(user_model.ExternalLoginUser)); err != nil {
			return err
		}
		if u.LoginType == auth_model.OAuth2 && u.LoginSource == source.ID {
			u.LoginType, u.LoginSource, u.LoginName = auth_model.NoType, 0, ""
		}
		if !u.IsPasswordSet() {
			u.ProhibitLogin = true
		}
		return user_model.UpdateUserCols(ctx, u, "login_type", "login_source", "login_name", "prohibit_login")
	})
}

// deletionBlocker is why user_service.DeleteUser would refuse u, as the portal calls it, or "".
func deletionBlocker(ctx stdctx.Context, u *user_model.User) (string, error) {
	if u.IsActive && user_model.IsLastAdminUser(ctx, u) {
		return bananawiki.RefusedLastAdmin, nil
	}
	if n, err := repo_model.CountRepositories(ctx, repo_model.CountRepositoryOptions{OwnerID: u.ID}); err != nil || n > 0 {
		return bananawiki.RefusedOwnsRepos, err
	}
	if n, err := organization.GetOrganizationCount(ctx, u); err != nil || n > 0 {
		return bananawiki.RefusedInOrganizations, err
	}
	if has, err := packages_model.HasOwnerPackages(ctx, u.ID); err != nil || has {
		return bananawiki.RefusedOwnsPackages, err
	}
	return "", nil
}

func taskUser(ctx stdctx.Context, source *auth_model.Source, sub string, u *user_model.User) (*bananawiki.AccountTaskUser, error) {
	if u == nil {
		return nil, nil //nolint:nilnil // nobody is linked
	}
	blocker, err := deletionBlocker(ctx, u)
	if err != nil {
		return nil, err
	}
	view := &bananawiki.AccountTaskUser{ID: strconv.FormatInt(u.ID, 10), Username: u.Name, HasPassword: u.IsPasswordSet(), IsAdmin: u.IsAdmin, Blocker: blocker}
	if link, has, err := user_model.GetExternalLogin(ctx, source.ID, sub); err != nil {
		return nil, err
	} else if has {
		if unix, ok := rawUnix(link.RawData["bananagit_linked_at"]); ok {
			view.LinkedAt = time.Unix(unix, 0).UTC().Format(time.DateTime)
		}
	}
	return view, nil
}

// nameProblem is why name cannot be given to a new user, or "".
func nameProblem(ctx stdctx.Context, name string) (string, error) {
	if len(name) > 40 || user_model.IsUsableUsername(name) != nil {
		return bananawiki.RefusedNameInvalid, nil
	}
	if taken, err := user_model.IsUserExist(ctx, 0, name); err != nil || taken {
		return bananawiki.RefusedNameTaken, err
	}
	return "", nil
}

// similarName is the closest free name: the same without what BananaGit does not take, then jane2, jane3...
func similarName(ctx stdctx.Context, name string) (string, error) {
	base, err := user_model.NormalizeUserName(name)
	if err != nil {
		return "", err
	}
	base = strings.Trim(base, "-_.")
	if len(base) > 34 {
		base = strings.TrimRight(base[:34], "-_.")
	}
	if base == "" {
		base = "member"
	}
	for number := 1; number < 100; number++ {
		candidate := base
		if number > 1 {
			candidate += strconv.Itoa(number)
		}
		problem, err := nameProblem(ctx, candidate)
		if err != nil {
			return "", err
		}
		if problem == "" {
			return candidate, nil
		}
	}
	return base + "-" + strings.ToLower(util.CryptoRandomString(5)), nil
}

// createFromPortal creates the user a task asks for and links it to the portal account.
func createFromPortal(ctx stdctx.Context, source *auth_model.Source, task *bananawiki.AccountTask) (*bananawiki.AccountTaskAnswer, error) {
	u, err := linkedUser(ctx, source, task.AccountID)
	if err != nil {
		return nil, err
	}
	if u != nil {
		// Made by this very task when its answer got lost: nobody has signed in to it yet.
		made := IsSSOOnly(ctx, u) && u.LastLoginUnix == 0
		return &bananawiki.AccountTaskAnswer{Status: "done", Existing: !made}, nil
	}
	name := strings.TrimSpace(task.Username)
	problem, err := nameProblem(ctx, name)
	if err != nil {
		return nil, err
	}
	if problem != "" {
		similar, err := similarName(ctx, name)
		if err != nil {
			return nil, err
		}
		if !task.Similar {
			return &bananawiki.AccountTaskAnswer{Status: "refused", Reason: problem, Suggestion: similar}, nil
		}
		name = similar
	}

	u = &user_model.User{Name: name, LoginType: auth_model.OAuth2, LoginSource: source.ID, LoginName: task.AccountID}
	options := &user_model.CreateUserOverwriteOptions{IsActive: optional.Some(true)}
	if u.Email, err = portalEmail(ctx, task.Email); err != nil {
		return nil, err
	}
	if u.Email == "" {
		// Nowhere to write to: an address of this site nobody receives, until the person adds one.
		u.Email = strings.ToLower(name) + "@" + setting.Service.NoReplyAddress
		options.KeepEmailPrivate = optional.Some(true)
		options.EmailNotificationsPreference = new(user_model.EmailNotificationsDisabled)
	}
	err = db.WithTx(ctx, func(ctx stdctx.Context) error {
		if err := user_model.AdminCreateUser(ctx, u, &user_model.Meta{}, options); err != nil {
			return err
		}
		if err := user_model.SetUserSetting(ctx, u.ID, settingSSOOnly, "1"); err != nil {
			return err
		}
		return externalaccount.LinkAccountToUser(ctx, source.ID, u, goth.User{
			Provider: source.Name, UserID: task.AccountID, NickName: task.PortalUsername, Email: task.Email,
			RawData: map[string]any{
				"sub": task.AccountID, "preferred_username": task.PortalUsername, "bananagit_link_rule": "created",
				"bananagit_linked_at": time.Now().Unix(),
			},
		})
	})
	if err != nil {
		return nil, err
	}
	audit.RecordAs(ctx, user_model.NewAuthSourceUser(), audit_model.UserCreate, u)
	deletionNotice(ctx, "BananaWiki Hosting created BananaGit user %s for its account %s (%s)", u.Name, task.PortalUsername, task.AccountID)
	return &bananawiki.AccountTaskAnswer{Status: "done"}, nil
}

// portalEmail is address when a new user can have it, else "": another user's address is never taken over.
func portalEmail(ctx stdctx.Context, address string) (string, error) {
	if address == "" || user_model.ValidateEmailForAdmin(address) != nil {
		return "", nil
	}
	used, err := user_model.IsEmailUsed(ctx, address)
	if err != nil || used {
		return "", err
	}
	return address, nil
}

// endFromPortal disconnects or deletes the user a task names.
func endFromPortal(ctx stdctx.Context, source *auth_model.Source, task *bananawiki.AccountTask) (*bananawiki.AccountTaskAnswer, error) {
	u, err := linkedUser(ctx, source, task.AccountID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return &bananawiki.AccountTaskAnswer{Status: "done"}, nil
	}
	refused := func(reason string) (*bananawiki.AccountTaskAnswer, error) {
		return &bananawiki.AccountTaskAnswer{Status: "refused", Reason: reason}, nil
	}
	if strconv.FormatInt(u.ID, 10) != task.UserID {
		return refused(bananawiki.RefusedNotLinked)
	}
	if task.Action == bananawiki.TaskDelete {
		blocker, err := deletionBlocker(ctx, u)
		if err != nil {
			return nil, err
		}
		if blocker != "" {
			return refused(blocker)
		}
		if err := user_service.DeleteUser(ctx, u, false); err != nil {
			return nil, err
		}
		deletionNotice(ctx, "BananaWiki Hosting deleted BananaGit user %s of its account %s (%s)", u.Name, task.PortalUsername, task.AccountID)
		return &bananawiki.AccountTaskAnswer{Status: "done"}, nil
	}
	if !u.IsPasswordSet() && u.IsActive && user_model.IsLastAdminUser(ctx, u) {
		return refused(bananawiki.RefusedLastAdmin) // locked, nobody could administer this site
	}
	if err := detach(ctx, source, u); err != nil {
		return nil, err
	}
	if err := endSessionsBefore(ctx, u.ID, time.Now().Unix()); err != nil {
		log.Error("BananaGit: signing %s out: %v", u.Name, err)
	}
	deletionNotice(ctx, "BananaWiki Hosting disconnected BananaGit user %s from its account %s (%s)%s", u.Name, task.PortalUsername, task.AccountID,
		util.Iif(u.ProhibitLogin, ": it has no password, so its sign-in is disabled until an administrator sets one and enables it again", ""))
	return &bananawiki.AccountTaskAnswer{Status: "done"}, nil
}

// carryOut does one task. What goes wrong is logged here and the portal is told that it failed: one task must not hold
// up the others.
func carryOut(ctx stdctx.Context, source *auth_model.Source, task *bananawiki.AccountTask) *bananawiki.AccountTaskAnswer {
	var answer *bananawiki.AccountTaskAnswer
	var err error
	switch task.Action {
	case bananawiki.TaskCreate:
		answer, err = createFromPortal(ctx, source, task)
	case bananawiki.TaskUnlink, bananawiki.TaskDelete:
		answer, err = endFromPortal(ctx, source, task)
	default:
		answer = &bananawiki.AccountTaskAnswer{Status: "done"}
	}
	if err != nil {
		log.Error("BananaGit: task %d of BananaWiki Hosting (%s %s): %v", task.ID, task.Action, task.AccountID, err)
		answer = &bananawiki.AccountTaskAnswer{Status: "refused", Reason: bananawiki.RefusedFailed}
	}
	u, err := linkedUser(ctx, source, task.AccountID)
	if err == nil {
		answer.User, err = taskUser(ctx, source, task.AccountID, u)
	}
	if err != nil {
		log.Error("BananaGit: reading the user of %s: %v", task.AccountID, err)
	}
	return answer
}

// ApplyAccountTasks carries out what the portal's administrators asked for (the cron task
// "bananagit_hosting_accounts"). Nothing is fetched while PORTAL_MANAGES_ACCOUNTS is off, which is how the portal knows.
func ApplyAccountTasks(ctx stdctx.Context) error {
	if !setting.BananaGit.PortalManagesAccounts {
		return nil
	}
	source, err := HostingSource(ctx)
	if err != nil || source == nil {
		return err
	}
	client, err := signOutClient(source)
	if err != nil {
		return err
	}
	tasks, err := client.FetchAccountTasks(ctx)
	if errors.Is(err, bananawiki.ErrTasksUnsupported) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the account tasks of BananaWiki Hosting: %w", err)
	}
	for _, task := range tasks {
		if err := client.AnswerAccountTask(ctx, task.ID, carryOut(ctx, source, task)); err != nil {
			return fmt.Errorf("answering task %d of BananaWiki Hosting: %w", task.ID, err) // listed again, and answered then
		}
	}
	return nil
}
