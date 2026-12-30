// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananawiki

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gitea.dev/modules/json"
)

// One sign-in and one sign-out for the suite: the portal's "Keep me signed in" claim, its back-channel sign-out
// (POST /oauth/signout) and the list of sign-outs every wiki and app fetches (GET /oauth/signouts).
const (
	SignOutPath  = "/oauth/signout"
	SignOutsPath = "/oauth/signouts"
	UnlinkPath   = "/oauth/unlink"

	maxSignOutsResponse = 1 << 20
	signOutTimeout      = 10 * time.Second
	maxAccountID        = 200
)

// ErrSignOutsUnsupported is returned by Fetch when the portal has no list of sign-outs (a release before it).
var ErrSignOutsUnsupported = errors.New("bananawiki: the portal has no list of sign-outs")

// KeepSignedIn reports whether the portal sign-in behind a profile asked to stay signed in ("Keep me signed in").
func KeepSignedIn(raw map[string]any) bool {
	keep, ok := raw["keep_signed_in"].(bool)
	return ok && keep
}

// The reasons of a sign-out that ask for more than ending sessions: the portal account was deleted, and its
// link goes (ReasonDeleted), or the hosting administrator chose to delete the accounts linked to it too
// (ReasonDeletedEverywhere). Any other reason, or none (an older portal), only ends sessions.
const (
	ReasonDeleted           = "deleted"
	ReasonDeletedEverywhere = "deleted_everywhere"
)

// SignOutEvent asks to end the sessions of the account linked to AccountID that started at or before At.
type SignOutEvent struct {
	ID        int64
	AccountID string
	At        time.Time
	Reason    string // "" when the portal sent none
}

// SignOutClient talks to the portal with the OAuth2 client credentials of the authentication source.
type SignOutClient struct {
	BaseURL      string // the portal, e.g. https://hosting.bananawiki.com
	ClientID     string
	ClientSecret string
	HTTPClient   *http.Client
}

func (c *SignOutClient) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{
		Timeout: signOutTimeout,
		// the portal answers itself: a redirect would carry the credentials elsewhere
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *SignOutClient) do(req *http.Request) (*http.Response, error) {
	req.SetBasicAuth(c.ClientID, c.ClientSecret)
	req.Header.Set("Accept", "application/json")
	return c.client().Do(req)
}

// SignOutEverywhere asks the portal to sign the account out of the whole suite: the portal, its wikis and apps.
func (c *SignOutClient) SignOutEverywhere(ctx context.Context, accountID string) error {
	return c.post(ctx, SignOutPath, accountID)
}

// Disconnected tells the portal that the account was disconnected here: it forgets the consent and no longer lists
// this app as connected. A portal from before release 1.9.8 answers 403.
func (c *SignOutClient) Disconnected(ctx context.Context, accountID string) error {
	return c.post(ctx, UnlinkPath, accountID)
}

func (c *SignOutClient) post(ctx context.Context, path, accountID string) error {
	if accountID == "" || len(accountID) > maxAccountID {
		return errors.New("bananawiki: no portal account")
	}
	form := url.Values{"account_id": {accountID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bananawiki: the portal answered %d to %s", resp.StatusCode, path)
	}
	return nil
}

type signOutsAnswer struct {
	Events []struct {
		ID        int64  `json:"id"`
		AccountID string `json:"account_id"`
		At        string `json:"at"`
		Reason    string `json:"reason"`
	} `json:"events"`
	Latest *int64 `json:"latest"`
	More   bool   `json:"more"`
}

// parsePortalTime reads the portal's UTC timestamps ("2026-12-18 10:42:07", or RFC 3339).
func parsePortalTime(value string) (time.Time, error) {
	if t, err := time.ParseInLocation(time.DateTime, value, time.UTC); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, value)
}

// Fetch returns the sign-outs after the event id after, oldest first, the newest id the portal has for this
// client (-1 when it does not say) and whether more follow. An event that is not well formed refuses the page.
func (c *SignOutClient) Fetch(ctx context.Context, after int64) (events []SignOutEvent, latest int64, more bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+SignOutsPath+"?after="+strconv.FormatInt(after, 10), nil)
	if err != nil {
		return nil, -1, false, err
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, -1, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, -1, false, ErrSignOutsUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		return nil, -1, false, fmt.Errorf("bananawiki: the portal answered %d to the list of sign-outs", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSignOutsResponse+1))
	if err != nil {
		return nil, -1, false, err
	}
	if len(body) > maxSignOutsResponse {
		return nil, -1, false, errors.New("bananawiki: the list of sign-outs is too large")
	}
	var answer signOutsAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, -1, false, fmt.Errorf("bananawiki: invalid list of sign-outs: %w", err)
	}
	latest = -1
	if answer.Latest != nil && *answer.Latest >= 0 {
		latest = *answer.Latest
	}
	for _, e := range answer.Events {
		at, err := parsePortalTime(e.At)
		if err != nil || e.ID <= after || e.AccountID == "" || len(e.AccountID) > maxAccountID {
			return nil, -1, false, errors.New("bananawiki: the portal sent an invalid sign-out")
		}
		events = append(events, SignOutEvent{ID: e.ID, AccountID: e.AccountID, At: at.UTC(), Reason: e.Reason})
	}
	return events, latest, answer.More, nil
}
