# Signing in with SSO

BananaGit can let people sign in with their BananaWiki Hosting account.
Signing in this way is called **SSO** (single sign-on). It is the portal's
OAuth 2.0 sign-in. Using it is optional: nothing changes until you add the
source below. It has no accounts of its own: it works with the accounts,
passwords, two-step codes and database of BananaWiki Hosting, so people sign
in with the credentials they use on the portal and BananaGit never sees the
password.

BananaGit adds an OAuth2 provider, **SSO**, to Gitea's authentication sources
(the code is in `services/auth/source/oauth2/bananawiki/`). Everything else is Gitea's own OAuth2 sign-in: account linking, auto-registration and the
settings below work as they do for GitHub or GitLab.

What the provider does, following the portal's contract:

* it uses PKCE S256 and checks `state`;
* it asks for the `profile` and `email` scopes (plus any "Additional Scopes");
* it reads the profile with `Authorization: Bearer`, never with the token in
  the URL;
* it keys accounts on the portal's `sub` only, never on the user name or the
  email;
* it passes on the email only when the portal marks it verified.

The portal issues no refresh tokens, so Gitea's OAuth2 sync job never touches
these accounts. Admin rights stay local: the portal does not send them to apps.

## 1. Register the app on the portal

Sign in to BananaWiki Hosting and open **Account → Developer apps**. Create an
app with this redirect URI:

```text
https://<your BananaGit>/user/oauth2/<authentication name>/callback
```

* `<your BananaGit>` is Gitea's `ROOT_URL` (with its sub-path, if any).
* `<authentication name>` is the name you give the source in step 2:
  `SSO` unless you change it. It also appears on the sign-in button
  ("Sign in with SSO").
* The portal compares redirect URIs exactly: same letter case, no trailing
  slash. Once you type the name in step 2, the admin form shows the exact URI
  under "Tips".

**What the button says.** The button shows the authentication name. A source
that still has the former default name `E-PEEL` is shown as `SSO`; its real
name, and with it the redirect URI, stays the same, so nothing has to change on
the portal. To use any other wording without touching the source:

```ini
[bananagit]
SIGNIN_NAME = E-PEEL ; "Sign in with E-PEEL"
```

To rename the source itself, first add
`https://<your BananaGit>/user/oauth2/<new name>/callback` to the app's
redirect URIs on the portal, then change the authentication name. Account links
are stored by the source's id, not its name.

Copy the client ID (`bwa_…`) and the client secret; the secret is shown only
once. Until a hosting administrator has reviewed the app, only its owner and
hosting administrators can sign in with it, which is enough to test it.

## 2. Add the authentication source

In **Site Administration → Identity & Access → Authentication Sources → Add
Authentication Source**:

| Field | Value |
| --- | --- |
| Authentication Type | OAuth2 |
| Authentication Name | `SSO` (the name used in the redirect URI; filled in when you pick the provider). Only letters, digits, `.`, `-` and `_` are accepted: a name that needs escaping, such as `SSO Auth`, would give a redirect URI the portal refuses |
| OAuth2 Provider | SSO |
| Client ID (Key) / Client Secret | from step 1 |
| Icon URL | optional; without it a book icon is shown |
| Use Custom URLs Instead of Default URLs | checked, with your portal's addresses: `https://<your portal>/oauth/authorize`, `/oauth/token` and `/oauth/userinfo` |
| Skip local 2FA | unchecked |
| Additional Scopes | empty |
| This Authentication Source is Activated | checked |

A source with `/sso/…` in its URLs, from release 1.9.7 of the portal, keeps
working: the portal still answers there. So does a source saved without
addresses, before they had to be entered: it uses the BananaWiki project's own
portal, and its form shows that portal's addresses.

The same from the command line (as the service's user, with the service's
`app.ini`):

```sh
/opt/bananagit/current admin auth add-oauth --config <app.ini> \
  --name SSO --provider bananawiki --key bwa_... --secret ... \
  --use-custom-urls true \
  --custom-auth-url https://<your portal>/oauth/authorize \
  --custom-token-url https://<your portal>/oauth/token \
  --custom-profile-url https://<your portal>/oauth/userinfo
```

After a secret rotation on the portal, update it in the admin form or with
`admin auth update-oauth --id <id> --secret ...` (`admin auth list` shows the
id).

People with an existing BananaGit account link it in **Settings → Security →
Manage Linked Accounts → Link Account**. Someone signing in with an unknown
portal account gets Gitea's "link account" page: create a new account, or
connect an existing one by entering its password (and its two-factor code).
That page takes the password with `SIGNIN_MODE = hosting` too: the mode hides
the password form on the sign-in page, not here.

An administrator can also link accounts: **Site Administration → Identity &
Access → Account links** (next section).

### Account links

The page lists the users, which of them are linked to a BananaWiki Hosting
account, and how many active users (and administrators) are not linked yet,
with the exact `SIGNIN_MODE = hosting` step. From there an administrator can:

* link one user: a BananaGit user and a hosting username (looked up at the
  portal) or a hosting account id (`sub`, typed in);
* link many users at once: same username (case does not matter), same
  verified email, or both;
* link from a pasted list, one `local_username,hosting_username` (or
  `local_username,hosting_sub`) per line, at most 500 lines;
* unlink a user (not an account that was created by signing in with
  SSO: that link is its only way in).

Every run shows a preview first: *will link*, *already linked*, *conflict*
(hosting account linked to someone else, user linked to another hosting
account, several candidates, suspended or pending hosting account),
*not found* and *skipped* (administrators unless "Include administrators" is
ticked, disabled accounts). **Apply** links only the *will link* rows of that
preview: if anything changed in between, nothing is linked and the new
preview is shown. Links are the same rows Gitea writes when a user links an
account (`external_login_user`). Every link and unlink goes to the server log
and to **System Notices** (who, which accounts, which rule).

Looking accounts up needs a portal API token of a hosting administrator with
the `accounts:lookup` scope:

```ini
[bananagit]
PORTAL_LOOKUP_TOKEN = ...
; or, read from a file:
; PORTAL_LOOKUP_TOKEN_URI = file:/etc/bananagit/portal-lookup-token
```

The portal's address comes from the token URL of the SSO
source. Without a token the page only accepts account ids (`sub`) typed in.

### Accounts managed from the portal

The portal's administrators can create, disconnect and delete a person's
BananaGit user from that person's page on the portal (**Admin → Accounts → an
account → Connected accounts**). It is off by default. Both sides switch it on:

```ini
[bananagit]
PORTAL_MANAGES_ACCOUNTS = true
```

and, on the portal, **Admin → Apps → BananaGit → Accounts managed from the
portal** (on from the start for an app an administrator registered). Turn it on
only for a portal you run or trust with that. It works with
`DISABLE_REGISTRATION = true`, so BananaGit can stay closed to everyone the
portal's administrators did not choose.

* **Create** makes an ordinary user, never an administrator, with the user name
  the administrator typed (or a similar one when it is taken), connected to the
  hosting account. It gets the account's confirmed email address when that is
  free here; otherwise an address of `[service] NO_REPLY_ADDRESS`, without
  notifications. An existing user is never connected by its name: that takes its
  password, or [Account links](#account-links).
* **Somebody who signs in with SSO before they have a user** is told to ask an
  administrator for one, while registration is closed.
* **No password.** The user has none, and can neither set one nor get one by
  email: SSO opens the account. They add SSH keys or access tokens for Git, as
  everyone does. An administrator who sets a password (**Site Administration →
  User Accounts**) makes it an ordinary user. A passkey or OpenID the person
  adds also signs them in, without the portal, unless `SIGNIN_MODE = hosting`
  turns those off.
* **Disconnect** ends the user's sessions. With a password they go on as an
  ordinary user. Without one their sign-in is disabled (**Disable sign-in**),
  which also stops their SSH keys and access tokens. To reopen the account, set
  a password or connect it again, and take the tick off *Disable sign-in*.
* **Delete** works like the site administration without purging: what the user
  wrote in other people's repositories stays, shown as *Ghost*. Nobody who owns
  repositories or packages or belongs to an organization is deleted, nor the
  last administrator: the portal says why, before and after.

BananaGit asks the portal what to do with the cron task *Create,
disconnect or delete accounts for BananaWiki Hosting* (`bananagit_hosting_accounts`,
every 5 seconds), using the source's client ID and secret, and opens no address
for it. Everything done is in the server log and in **System Notices**.

### Two-step codes

Sign-ins through the SSO source do not ask for BananaGit's own
two-step code: the portal asks for its own. Password sign-ins still ask.
`[bananagit] HOSTING_SKIPS_LOCAL_2FA = false` keeps asking after hosting
sign-ins too. Linking an existing account on the link-account page always asks
for its password and two-step code.

### Hosting administrators acting as an account

When the portal lets an administrator act as an account (portal setting
`admin_app_signin`), its sign-in tells BananaGit who is acting and until when.
BananaGit then:

* shows "*admin* is signed in as *user*" on every page;
* ends the session at the time the portal gave (at most 12 hours);
* refuses changing the password, two-step, emails, linked accounts, deleting
  the account, access tokens and OAuth2 applications, SSH, GPG and deploy
  keys, and authorising OAuth2 applications;
* never links or creates an account: an unknown hosting account is refused;
* refuses acting as a BananaGit administrator, and as an account that asks for
  BananaGit's own two-step code;
* records every such sign-in in the server log and in **System Notices**.

`[bananagit] ALLOW_ACTING_ADMINS = false` refuses these sign-ins altogether
(sessions already open end at their next request).

### Staying signed in, and one sign-out for the suite

BananaWiki Hosting, its wikis, BananaChat and BananaGit sign in and out
together when they share the portal:

* **Stay signed in** is chosen once, on the portal's sign-in page. A
  sign-in through it that asked to stay signed in (the portal's
  `keep_signed_in` claim) gets BananaGit's own "Remember this device" cookie
  (`[security] LOGIN_REMEMBER_DAYS`); any other ends with the browser.
  Password sign-ins keep Gitea's own "Remember this device" box.
* **Signing out of BananaGit** signs an account linked to SSO
  out of everything: BananaGit asks the portal (`POST /oauth/signout`, with the
  source's client id and secret), which ends the account's portal sessions and
  tells every wiki and app it signed in to.
* **Signing out of the portal, a wiki or BananaChat** reaches BananaGit through
  the portal's list of sign-outs, which the cron task *Apply sign-outs from
  BananaWiki Hosting* (`bananagit_hosting_signouts`, every 5 seconds) reads with
  the same credentials. The sessions of the connected account that started
  before the sign-out end at their next request, also those started with a
  BananaGit password, and its "Remember this device" cookies stop working.
* **Removing BananaGit's access** on the portal (**Your account → Connected
  wikis and apps**) signs the account out here in the same way.
* **Disconnecting** the account here (**Settings → Security**, or an
  administrator under **Account links**) withdraws the consent on the portal
  and ends the account's sessions on other devices.
* **Impersonating somebody** (**Site Administration → a user → Impersonate**)
  happens in the administrator's own session: only the administrator's sign-out
  ends it, not the impersonated user's.
* **Deleting the portal account** reaches BananaGit the same way, and the
  BananaGit user loses its link within seconds (reason `deleted`): it stays as
  an ordinary user, signing in with its BananaGit password. One without a
  password has its sign-in disabled, SSH keys and access tokens included, until
  an administrator gives it one or connects it again, and enables it. When
  the hosting administrator chose to delete the accounts in the wikis and apps
  too (reason `deleted_everywhere`), the user is deleted the way the site
  administration deletes one without purging: what it wrote in other people's
  repositories (issues, comments, pull requests) stays, shown as *Ghost*. A
  user who owns repositories or packages or belongs to an organization, and
  the last administrator, are never deleted this way: they stay, unlinked, and
  a system notice (*Site administration → System notices*) says why, so an
  administrator can move the repositories and delete the user by hand. Only a
  link not made or used after the deletion is touched, so an account linked
  again since (a portal restored from an older backup sends its events again)
  stays as it is.

A portal from before this feature has no list of sign-outs; the task then does
nothing. Nothing needs configuring: the authentication source already holds
everything it uses.

### Signing out after inactivity (shared and public computers)

A web session without "Remember this device" (a password sign-in with the box
unticked, or an SSO sign-in without **Stay signed in**) ends
after 10 minutes nobody uses it, as on the portal, the wikis and BananaChat:

```ini
[bananagit]
IDLE_SIGN_OUT_MINUTES = 10 ; 0: never
```

* **Activity** is what a person does: opening a page or sending a form
  themselves (browsers mark those navigations `Sec-Fetch-User: ?1`), and
  typing, clicking or scrolling, which `bananagit/idle.js` reports at most once
  a minute (`POST /-/bananagit/activity`). Requests pages make by themselves
  (notifications, stopwatches) leave the clock running. A browser that sends no
  `Sec-Fetch-*` headers counts every request.
* **When the time is up** an open page goes to `/-/bananagit/idle`, which ends
  the session and shows the sign-in page, so nothing stays on the screen; a
  session another tab kept in use goes back. A request that comes later finds
  the session ended and leads to the sign-in page too.
* Sessions remembered on the device, Git over HTTP and API tokens are not
  affected. The sign-in page says under "Remember this device" what leaving it
  unticked means.

## 3. Optional: SSO as the only way in

### SIGNIN_MODE = hosting

One BananaGit setting does it (read before you switch: [Do not lock yourself
out](#do-not-lock-yourself-out)):

```ini
[bananagit]
; default: both
SIGNIN_MODE = hosting

[service]
; no local sign-up page: anyone with a portal account gets a BananaGit account
ALLOW_ONLY_EXTERNAL_REGISTRATION = true
; or, accounts by administrators only (see below):
; DISABLE_REGISTRATION = true

[oauth2_client]
ENABLE_AUTO_REGISTRATION = true
USERNAME = nickname
ACCOUNT_LINKING = login
```

Restart BananaGit. With `hosting`, whatever `app.ini` says, BananaGit turns
off:

* the password form (`[service] ENABLE_PASSWORD_SIGNIN_FORM`), for
  administrators too;
* passkeys (`ENABLE_PASSKEY_AUTHENTICATION`);
* OpenID sign-in and sign-up (`[openid] ENABLE_OPENID_SIGNIN`,
  `ENABLE_OPENID_SIGNUP`);
* the automatic redirect (`ENABLE_AUTO_OAUTH2_REDIRECT`): the sign-in page
  and the home page show a "Sign in with SSO" button.

It does not touch Git: SSH keys and access tokens over HTTPS work as before.
Git with a password over HTTPS follows `[service] ENABLE_BASIC_AUTHENTICATION`
as usual (see the strict option below). Any other active OAuth2 source still
shows its own button, so do not add one.

At startup BananaGit warns in the log, and on the admin dashboard, when there
is no active SSO source, or when the local sign-up page is
still open.

#### Accounts by administrators only

With `[service] DISABLE_REGISTRATION = true`, a portal account alone does not
get anyone in. The simplest way to let somebody in is from the portal, without
any password: [Accounts managed from the
portal](#accounts-managed-from-the-portal).

Without it, an administrator creates the BananaGit account (**Site
Administration → Identity & Access → User Accounts → Create User Account**)
and gives its user name and password to the person. They choose "Sign in
with SSO", sign in to the portal, and on the page that follows connect
that account with the user name and password (and its two-factor code). From
then on the portal sign-in takes them straight in. The "Create a new account"
tab only says that registration is disabled.

To go back: set `SIGNIN_MODE = both` (or remove it) and restart; the
`[service]` and `[openid]` settings apply again.

### Setting by setting

The same with Gitea's own settings in `app.ini`, if you want to pick them one
by one:

```ini
[service]
; hide the password form and refuse password sign-in on /user/login
ENABLE_PASSWORD_SIGNIN_FORM = false
; new accounts only through an external source (no local sign-up page)
ALLOW_ONLY_EXTERNAL_REGISTRATION = true
; optional, strict: no passwords over HTTP Basic either (tokens still work)
ENABLE_BASIC_AUTHENTICATION = false

[oauth2_client]
; create the account on first sign-in
ENABLE_AUTO_REGISTRATION = true
; user name from the portal's preferred_username
USERNAME = nickname
; on a name or email clash: show the link-account page
ACCOUNT_LINKING = login
; the provider passes only emails the portal has verified
REGISTER_EMAIL_CONFIRM = false
```

Notes:

* **`ACCOUNT_LINKING = login`, not `auto`.** With `auto`, Gitea links a new
  portal account to the existing BananaGit account that has the same user
  name or email, without asking for its password. Portal user names and
  emails must not decide who owns an account; with `login` the person has to
  prove they own the BananaGit account (password and two-factor code).
* **Email confirmation.** `[oauth2_client] REGISTER_EMAIL_CONFIRM` (it
  defaults to `[service] REGISTER_EMAIL_CONFIRM`) applies to auto-registered
  accounts, whose email the portal has already verified. A portal account
  without a verified email cannot be auto-registered: the person gets the
  link-account page and types an email, and that account follows
  `[service] REGISTER_EMAIL_CONFIRM`; keep that on if mail is set up.
  `[service] REGISTER_MANUAL_CONFIRM = true` holds every new account until an
  administrator activates it.
* **Taken names.** If the portal name is already used in BananaGit, the
  person gets the link-account page and can choose another name.
* **Passkeys.** Local accounts with a passkey can still sign in with it. Set
  `[service] ENABLE_PASSKEY_AUTHENTICATION = false` (and keep
  `ENABLE_OPENID_SIGNIN = false`) to remove that too; with only one OAuth2
  source left, the login page then goes straight to the portal.
* **Git over HTTPS.** Accounts created through the portal have no password:
  use SSH keys or personal access tokens (Settings → Applications).

### Do not lock yourself out

With `SIGNIN_MODE = hosting` or `ENABLE_PASSWORD_SIGNIN_FORM = false`,
password sign-in is refused for everyone, administrators included. With
`SIGNIN_MODE = hosting` an administrator who is not linked yet still gets in
by signing in to the portal and connecting the account with its password; with
`ENABLE_PASSWORD_SIGNIN_FORM = false` alone there is no such form. Before
switching:

1. Sign in as an administrator with your password and link your account to
   your portal account (Settings → Security → Manage Linked Accounts → Link
   Account → SSO). Check that you can sign in through the portal.
2. Keep a way back that does not depend on the portal (it can be down, the
   app secret can be rotated, the app can be suspended):
   * a passkey on a local administrator account, if passkeys stay enabled
     (`SIGNIN_MODE = hosting` turns them off); or
   * shell access to the server: set `[bananagit] SIGNIN_MODE = both` and
     `ENABLE_PASSWORD_SIGNIN_FORM = true` again and restart BananaGit, and if
     needed reset a password with
     `/opt/bananagit/current admin user change-password --config <app.ini>
     --username <admin> --password ...` (as the service's user);
     `admin user create --admin ...` creates a new administrator.

A portal account that is suspended (`403 account_suspended`) can no longer
sign in, but BananaGit sessions already open stay valid until they expire;
disable the BananaGit account too when you need to cut access at once.
