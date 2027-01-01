// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananawiki

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"gitea.dev/modules/json"
)

// Accounts the portal's administrators manage here: the tasks the portal keeps for this app
// (GET /oauth/accounts/tasks) and their answers (POST /oauth/accounts/tasks/<id>).
const (
	AccountTasksPath = "/oauth/accounts/tasks"

	maxAccountTasks = 50
	maxTaskText     = 255
)

// ErrTasksUnsupported is returned by FetchAccountTasks when the portal keeps no tasks for this app: a release before
// them, or its administrators have not switched them on for it.
var ErrTasksUnsupported = errors.New("bananawiki: the portal manages no accounts here")

// What a task asks for.
const (
	TaskCheck  = "check"  // say which user the portal account is linked to
	TaskCreate = "create" // create a user without a password, linked to the portal account
	TaskUnlink = "unlink" // drop the link, keep the user
	TaskDelete = "delete" // delete the user
)

// AccountTask is one thing the portal's administrators asked for.
type AccountTask struct {
	ID             int64  `json:"id"`
	Action         string `json:"action"`
	AccountID      string `json:"account_id"`
	PortalUsername string `json:"portal_username"`
	Username       string `json:"username"` // create: the name wanted
	Similar        bool   `json:"similar"`  // create: a similar name will do when it is taken
	UserID         string `json:"user_id"`  // unlink, delete: the user the portal shows
	Email          string `json:"email"`    // create: the confirmed address of the portal account, if any
}

// AccountTaskUser is what the portal is told about the user a portal account is linked to.
type AccountTaskUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	IsAdmin     bool   `json:"is_admin"`
	Blocker     string `json:"blocker"` // why it cannot be deleted: one of the Refused... reasons, or ""
	LinkedAt    string `json:"linked_at,omitempty"`
}

// Why a task is refused.
const (
	RefusedNameTaken       = "username_taken"
	RefusedNameInvalid     = "username_invalid"
	RefusedNotLinked       = "not_linked"
	RefusedLastAdmin       = "last_admin"
	RefusedOwnsRepos       = "owns_repositories"
	RefusedInOrganizations = "in_organizations"
	RefusedOwnsPackages    = "owns_packages"
	RefusedFailed          = "failed"
)

// AccountTaskAnswer tells the portal how a task went. User is the user the portal account is linked to now, or nil.
type AccountTaskAnswer struct {
	Status     string           `json:"status"` // done or refused
	Reason     string           `json:"reason,omitempty"`
	Suggestion string           `json:"suggestion,omitempty"` // a free name
	Existing   bool             `json:"existing,omitempty"`   // create: the portal account was linked already
	User       *AccountTaskUser `json:"user"`
}

func (t *AccountTask) valid() bool {
	switch t.Action {
	case TaskCheck, TaskCreate, TaskUnlink, TaskDelete:
	default:
		return false
	}
	return t.ID > 0 && ValidSub(t.AccountID) && len(t.Username) <= maxTaskText && len(t.PortalUsername) <= maxTaskText &&
		len(t.Email) <= maxTaskText && len(t.UserID) <= maxTaskText
}

// FetchAccountTasks returns what the portal asks this app to do, oldest first. Asking is how the portal knows that
// BananaGit lets it. Tasks that are not well formed are left out.
func (c *SignOutClient) FetchAccountTasks(ctx context.Context) ([]*AccountTask, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+AccountTasksPath+"?scope=email", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusForbidden:
		return nil, ErrTasksUnsupported
	default:
		return nil, fmt.Errorf("bananawiki: the portal answered %d to the list of account tasks", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSignOutsResponse+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSignOutsResponse {
		return nil, errors.New("bananawiki: the list of account tasks is too large")
	}
	var list struct {
		Tasks []*AccountTask `json:"tasks"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("bananawiki: invalid list of account tasks: %w", err)
	}
	tasks := make([]*AccountTask, 0, len(list.Tasks))
	for _, t := range list.Tasks {
		if t != nil && t.valid() && len(tasks) < maxAccountTasks {
			tasks = append(tasks, t)
		}
	}
	return tasks, nil
}

// AnswerAccountTask tells the portal how a task went. Until it took the answer it lists the task again.
func (c *SignOutClient) AnswerAccountTask(ctx context.Context, id int64, answer *AccountTaskAnswer) error {
	body, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+AccountTasksPath+"/"+strconv.FormatInt(id, 10), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bananawiki: the portal answered %d to the answer of task %d", resp.StatusCode, id)
	}
	return nil
}
