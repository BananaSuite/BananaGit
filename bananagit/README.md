# BananaGit

BananaGit is Officina Tecnologica's fork of [Gitea](https://about.gitea.com), in
the colours of the other Banana tools and with an updater that works like
BananaWiki's. Apart from what is listed below it is Gitea, unchanged: the same
features, database and `app.ini`.

Contributions go to <https://github.com/BananaSuite/BananaGit>;
`git.officinatecnologica.eu` carries a mirror. Changes that are not about
BananaGit's name, look or updater belong upstream, in Gitea.

## What differs from Gitea

Everything of ours is in this short list, so merging an upstream release stays easy.

| What | Where |
| --- | --- |
| Themes `bananagit-auto`, `bananagit-light`, `bananagit-dark` (new files that import Gitea's themes and override colours only) | `web_src/css/themes/theme-bananagit-*.css` |
| Default theme, page author and description | `modules/setting/ui.go` (3 lines) |
| Default name "BananaGit" | `modules/setting/server.go` (1 line) |
| Footer: "Powered by Gitea (BananaGit)" | `templates/base/footer_content.tmpl` (1 line) |
| Home page: our own short page (logo, name, `[ui.meta] DESCRIPTION`, "Sign in with E-PEEL" / "Sign in" / "Explore repositories" for visitors, optional links from `[bananagit] WIKI_URL` and `CHAT_URL`) in place of Gitea's | `templates/home.tmpl` (listed in [OURS](OURS)), `routers/web/bananagit/home.go`, `options/locale/locale_en-US.json` (`bananagit.home.*`) |
| Logo and favicon: the suite's banana | `assets/*.svg`, `public/assets/img/{logo,favicon,apple-touch-icon,avatar_default}.*`, made by `bananagit/branding/make-logo.py` |
| Sign-in with E-PEEL: a new OAuth2 provider, its admin tip (English) and icon mapping; under a "Sign in with E-PEEL" button, what the name stands for ("Electronic Pass for Entry, Enrolment and Login") | `services/auth/source/oauth2/bananawiki/`, `services/auth/source/oauth2/providers_{custom,base}.go`, `templates/admin/auth/new.tmpl`, `templates/user/auth/external_auth_methods.tmpl`, `options/locale/locale_en-US.json` (a few lines each); new: `templates/bananagit/signin_long_name.tmpl` |
| Easter eggs (the BananaSuite `banana-eggs/v1` format): settings, cleaner and its test vectors, find and page routes, admin editor, page templates, the suite's three shared front-end files (byte-identical copies) and English strings | new: `modules/setting/bananagit_eggs*.go`, `modules/setting/testdata/bananagit-eggs-vectors.json`, `routers/web/bananagit/`, `templates/bananagit/`, `templates/admin/config_settings/bananagit_eggs.tmpl`, `public/assets/bananagit/`; hooks: `routers/web/web.go` (2 lines), `templates/base/head.tmpl` (1 line), `templates/admin/config_settings/config_settings.tmpl` (1 line), `options/locale/locale_en-US.json` (a block of `bananagit.eggs.*` keys) |
| `[service] ENABLE_AUTO_OAUTH2_REDIRECT` (default `true`, as upstream): `false` keeps the sign-in page with its "Sign in with E-PEEL" button when that is the only way to sign in, instead of redirecting straight to it | `modules/setting/service.go` (2 lines), `routers/web/auth/auth.go` (1 line), `custom/conf/app.example.ini` (comment) |
| `[bananagit] SIGNIN_MODE = both \| hosting` (default `both`, as upstream): `hosting` leaves "Sign in with E-PEEL" as the only way to sign in on the web, turning off the password form, passkeys, OpenID and the automatic redirect; startup warnings when that locks people out ([docs](docs/bananawiki-hosting-login.md#signin_mode--hosting)) | new: `modules/setting/bananagit_signin*.go`; hooks: `modules/setting/service.go` (1 line), `custom/conf/app.example.ini` (a `[bananagit]` block) |
| Sign-in batch ([docs](docs/bananawiki-hosting-login.md#account-links)): hosting administrators acting as an account (`act` in userinfo: banner, time limit, refused security settings, no linking; `[bananagit] ALLOW_ACTING_ADMINS`), no local two-step after E-PEEL sign-ins (`HOSTING_SKIPS_LOCAL_2FA`), the admin page *Account links* (preview/apply linking, unlink, portal lookup with `PORTAL_LOOKUP_TOKEN`), E-PEEL wording on the link-account page and in Linked accounts | new: `modules/bananagit/`, `services/bananagit/`, `services/auth/source/oauth2/bananawiki/{acting,lookup}.go`, `routers/web/bananagit/{accountlinks,signin}.go`, `templates/bananagit/{account_links,acting_banner,acting_refused,admin_navbar,link_account_intro}.tmpl`; hooks: `routers/web/auth/oauth.go` (an import and 4 one-line hooks), `templates/base/head.tmpl` (1 line), `templates/admin/navbar.tmpl` (2 lines), `templates/user/auth/link_account.tmpl` (5 lines), `templates/user/settings/security/accountlinks.tmpl` (4 lines), `options/locale/locale_en-US.json` (`bananagit.acting.*`, `bananagit.links.*`, `bananagit.link.*`) |
| One sign-in and sign-out for the suite ([docs](docs/bananawiki-hosting-login.md#staying-signed-in-and-one-sign-out-for-the-suite)): BananaWiki Hosting's "Stay signed in" gives the "Remember this device" cookie, signing out here signs out of the portal and its wikis and apps, and the portal's sign-outs end hosting sessions here | new: `services/auth/source/oauth2/bananawiki/signout.go`, `services/bananagit/signout.go`, `services/cron/tasks_bananagit.go`; hooks: `routers/web/auth/oauth.go` (1 line), `routers/web/auth/auth.go` (an import and 1 line), `routers/web/bananagit/eggs.go` (the guard), `services/cron/tasks_extended.go` (1 line), `options/locale/locale_en-US.json` (2 keys) |
| Signing out after inactivity ([docs](docs/bananawiki-hosting-login.md#signing-out-after-inactivity-shared-and-public-computers)): a web session without "Remember this device" ends after `[bananagit] IDLE_SIGN_OUT_MINUTES` (10) without activity, as on the portal, the wikis and BananaChat | new: `services/bananagit/idle.go`, `routers/web/bananagit/idle.go`, `templates/bananagit/idle_head.tmpl`, `public/assets/bananagit/idle.js`; hooks: `modules/setting/bananagit_signin.go` (the setting), `routers/web/bananagit/eggs.go` (the guard, 2 routes), `templates/base/head.tmpl` (1 line), `templates/user/auth/signin_inner.tmpl` (the hint), `options/locale/locale_en-US.json` (2 keys) |
| Updater, release, sync and migration scripts, a systemd unit, these docs | `bananagit/`, `.github/workflows/bananagit-sync.yml` |
| Gitea's own CI workflows, issue templates and funding file are removed | `.github/` |
| Our own README in place of Gitea's | `README.md` |
| A short note on top of Gitea's security policy and translated READMEs | `SECURITY.md`, `README.zh-*.md` |

An administrator can still change name, theme and logo as in Gitea
(`APP_NAME`, `[ui] DEFAULT_THEME`, `custom/public/assets/img/`).

## Following Gitea

To stay small, this repository does not carry Gitea's history: `main` starts
from a snapshot of one Gitea release (named in `bananagit/UPSTREAM_VERSION`)
with our commits on top. `bananagit/scripts/sync-upstream.sh` fetches the next
Gitea release, applies the difference to `main` with a three-way merge and
commits it. Nobody writes code for this: files we replace entirely are listed
in [OURS](OURS) and skipped, so only the few lines we change inside Gitea's
own files can ever conflict. `bananagit/scripts/diff-upstream.sh` lists how
the tree differs from the Gitea release it is based on; anything beyond the
table above is drift to remove. On GitHub a daily workflow (`bananagit-sync`) runs it for the
newest Gitea release, whatever its series, builds the result, runs the tests
of our own code and opens a pull request that says how both went. When the
release does not apply cleanly it opens an issue that names the files to
resolve by hand instead. A maintainer merges the pull request and runs:

```sh
bananagit/scripts/release.sh     # builds the binaries, creates the signed tag v28.4.0.1
```

BananaGit tags are `vX.Y.Z.N`: Gitea's version plus our own counter. Servers
with automatic updates then install it (see [docs/updating.md](docs/updating.md)).
The tag is signed by a maintainer on purpose: a signing key in CI would let
anyone who takes over the workflow release code that every server installs as
root. To stop at a release that is not the newest, name it:
`bananagit/scripts/sync-upstream.sh v28.4.0`.

## Documentation

* [docs/updating.md](docs/updating.md): how servers update, automatic updates, settings, what to do when an update fails.
* [docs/releasing.md](docs/releasing.md): for maintainers: signing key, building, tagging and publishing a release.
* [docs/migrating-from-gitea.md](docs/migrating-from-gitea.md): moving a Gitea server to BananaGit.
* [docs/migrating-from-forgejo.md](docs/migrating-from-forgejo.md): moving a Forgejo server to BananaGit.
* [docs/bananawiki-hosting-login.md](docs/bananawiki-hosting-login.md): signing in with BananaWiki Hosting accounts, and making it the only way in.
* [docs/easter-eggs.md](docs/easter-eggs.md): the easter eggs, where they are stored and how to update the shared files.

## Coming from Gitea or Forgejo

See [docs/migrating-from-gitea.md](docs/migrating-from-gitea.md) and
[docs/migrating-from-forgejo.md](docs/migrating-from-forgejo.md).

## Building and trying it

```sh
TAGS="sqlite sqlite_unlock_notify" make build
./gitea web        # http://localhost:3000
```

Needs Go and Node.js as Gitea does. `make build` names the binary `gitea`
(upstream's default); releases are named `bananagit-<version>-<platform>`.
A local build reports its commit as the version; add
`GITEA_VERSION=28.4.0` to `make build` for a proper one.

## Licence and names

BananaGit keeps Gitea's **MIT licence** and copyright notices (see `LICENSE`);
our additions are under the same licence. It is not AGPL like the other Banana
tools, because the upstream code stays under its own licence.

BananaGit is not Gitea and is not endorsed by the Gitea project or Gitea
Limited: it has its own name and its own logo (the BananaSuite banana, by Luca
Zani), and says "Powered by Gitea" where Gitea does. The Gitea logo is no
longer used as the application's logo; the files of it that remain in the tree
are upstream's.
