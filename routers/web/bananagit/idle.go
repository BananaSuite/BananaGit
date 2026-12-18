// Copyright 2026 The BananaGit Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package bananagit

import (
	"html/template"

	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	bananagit_service "gitea.dev/services/bananagit"
	"gitea.dev/services/context"
)

// Idle is what bananagit/idle_head uses: how long this browser's session may stay unused (0: it stays signed
// in), and the page config of <script type="application/json" id="bananagit-idle"> for idle.js.
type Idle struct {
	ctx *context.Context
}

// Minutes is [bananagit] IDLE_SIGN_OUT_MINUTES, for the hint under "Remember this device" (0: switched off).
func (i *Idle) Minutes() int {
	return setting.BananaGit.IdleSignOutMinutes
}

// Notice is the sign-in page's message after a sign-out for inactivity (?idle=1, where IdlePath sends the page),
// or "". The reason travels in the address, not as a flashed message, so that a request the old page still had
// under way cannot take it with it.
func (i *Idle) Notice() string {
	if i.ctx.Doer != nil || i.ctx.Req.URL.Query().Get("idle") == "" || setting.BananaGit.IdleSignOutMinutes <= 0 {
		return ""
	}
	return i.ctx.Locale.TrString("bananagit.idle.signed_out", setting.BananaGit.IdleSignOutMinutes)
}

// Seconds is 0 when the session is not one that ends after inactivity.
func (i *Idle) Seconds() int64 {
	return bananagit_service.IdleSeconds(i.ctx)
}

// JSON is escaped for <script> (json.Marshal escapes <, > and &).
func (i *Idle) JSON() template.JS {
	data, err := json.Marshal(map[string]any{
		"seconds":  i.Seconds(),
		"activity": setting.AppSubURL + bananagit_service.ActivityPath,
		"url":      setting.AppSubURL + bananagit_service.IdlePath,
	})
	if err != nil {
		return "{}"
	}
	return template.JS(data) //nolint:gosec // JSON of numbers and site paths, escaped for <script>
}
