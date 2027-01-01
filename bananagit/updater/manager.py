"""Install a release: back up, switch the binary, check health, roll back on failure.

Layout under the root (``/opt/bananagit`` by default)::

    config/      settings.json, updates.json, allowed_signers, failed.json, history.jsonl
    releases/    one binary per installed version
    current ->   the running binary (the systemd unit's ExecStart)
    backups/     before-update-<time>/ : the database copy and a `dump` archive

This runs as root; the service does not, and it may be able to write app.ini
and its own data. So the backups belong to root alone, and app.ini, the
database and `dump` are only ever touched with the service account's rights: a
link or a path planted there leads nowhere the service could not go by itself.
"""

from __future__ import annotations

import configparser
import contextlib
import fcntl
import json
import os
import platform as host
import pwd
import re
import shutil
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

from .release import Source, UpdateError, asset_name, download, expected_checksum, version_of

DEFAULTS = {
    "urls": ["https://github.com/BananaSuite/BananaGit.git",
             "https://git.officinatecnologica.eu/BananaSuite/BananaGit.git"],
    "service": "bananagit", "user": "git", "app_ini": "/etc/bananagit/app.ini",
    "health_url": "http://127.0.0.1:3000/api/healthz", "health_timeout": 180, "version": "",
}
# What PostgreSQL restores in place: extensions and schemas may belong to the database's administrator, and stay.
_KEPT_IN_PLACE = re.compile(r"\d+; \d+ \d+ ((COMMENT|ACL) - )?(EXTENSION|SCHEMA) ")


def _ini_value(value: str | None) -> str:
    """A value of app.ini as Gitea reads it: between backticks or triple quotes, or up to a comment."""
    value = (value or "").strip()
    for quote in ('"""', "`"):
        end = value.rfind(quote)
        if value.startswith(quote) and end >= len(quote):
            return value[len(quote):end]
    value = re.split(r"[#;]", value, maxsplit=1)[0].strip()
    return value[1:-1] if len(value) >= 2 and value[0] == value[-1] and value[0] in "'\"" else value


def _why(error: BaseException) -> str:
    return str(error)[:2000] if isinstance(error, Exception) else "The update was interrupted."


def _read(path: Path, default: dict) -> dict:
    if not path.exists():
        return dict(default)
    try:
        return {**default, **json.loads(path.read_text(encoding="utf-8"))}
    except (ValueError, TypeError) as error:
        raise UpdateError(f"{path} is not a JSON object ({error}). Correct it; nothing was changed.") from None


def _write(path: Path, value: dict) -> None:
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(value, indent=2) + "\n")
    temporary.chmod(0o600)
    temporary.replace(path)


class Manager:
    def __init__(self, root: str | os.PathLike[str]):
        self.root = Path(root)
        self.config = self.root / "config"

    def settings(self) -> dict:
        return _read(self.config / "settings.json", DEFAULTS)

    def policy(self) -> dict:
        return _read(self.config / "updates.json", {"enabled": False, "interval_minutes": 60, "keep_backups": 3,
                                                    "unsigned": False})

    def signers(self) -> Path | None:
        path = self.config / "allowed_signers"
        return path if path.exists() else None

    @contextlib.contextmanager
    def alone(self):
        """One update at a time: the timer's and one run by hand would stop, switch and prune under each other."""
        with (self.config / "update.lock").open("w") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise UpdateError("Another update is running. Wait for it to finish.") from None
            yield

    def event(self, outcome: str, **details) -> dict:
        record = {"time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "outcome": outcome, **details}
        with (self.config / "history.jsonl").open("a") as log:
            log.write(json.dumps(record) + "\n")
        return record

    # The service

    def run(self, *command: str, user: str | None = None, check: bool = True, stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE, environment: dict | None = None) -> subprocess.CompletedProcess:
        """Run a command as root, or as *user* with that account's rights, environment and nothing else.

        *stdin* and *stdout* may be files only root can open: the command gets them already open.
        """
        options: dict = {}
        if user:
            try:
                account = pwd.getpwnam(user)
            except KeyError:
                raise UpdateError(f"There is no account {user!r}: set \"user\" in {self.config / 'settings.json'} to "
                                  "the one the service runs as.") from None
            options = {"user": account.pw_uid, "group": account.pw_gid, "umask": 0o077, "cwd": "/",
                       "extra_groups": os.getgrouplist(user, account.pw_gid), "start_new_session": True,
                       "env": {"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
                               "HOME": account.pw_dir, "USER": user, "LOGNAME": user, "LANG": "C.UTF-8",
                               **(environment or {})}}
        result = subprocess.run(command, stdin=stdin, stdout=stdout, stderr=subprocess.PIPE, text=True, timeout=3600,
                                check=False, **options)
        if check and result.returncode:
            raise UpdateError(f"{Path(command[0]).name} failed: {(result.stderr or '').strip()[-1000:] or 'no message'}")
        return result

    def healthy(self, settings: dict) -> bool:
        deadline = time.monotonic() + int(settings["health_timeout"])
        while time.monotonic() < deadline:
            try:
                with urllib.request.urlopen(settings["health_url"], timeout=5) as response:  # noqa: S310
                    if response.status == 200 and json.load(response)["status"] == "pass":
                        return True
            except (OSError, ValueError, LookupError, TypeError):
                pass
            time.sleep(3)
        return False

    def switch(self, version: str) -> None:
        link = self.root / "current.new"
        link.unlink(missing_ok=True)
        link.symlink_to(Path("releases") / version / "bananagit")
        link.replace(self.root / "current")

    # Backup and restore of the database

    def database(self, settings: dict) -> dict:
        """The ``[database]`` section of app.ini, read as the service. The service may have written it: use its
        values with the service's rights only."""
        text = self.run("cat", "--", settings["app_ini"], user=settings["user"]).stdout
        parser = configparser.ConfigParser(interpolation=None, strict=False, allow_no_value=True)
        try:
            parser.read_string("[DEFAULT]\n" + "\n".join(line.strip() for line in text.splitlines()))
        except configparser.Error as error:
            raise UpdateError(f"{settings['app_ini']} cannot be read: {error}") from None
        if not parser.has_section("database"):
            return {}
        return {key: _ini_value(value) for key, value in parser["database"].items()}

    @staticmethod
    def sqlite_path(database: dict) -> str:
        path = database.get("path", "")
        if not path.startswith("/"):
            raise UpdateError("Write the database's absolute PATH in the [database] section of app.ini.")
        return path

    @staticmethod
    def postgres(database: dict) -> dict:
        """The connection BananaGit itself uses, as environment variables, so that no password is on a command line."""
        address, port = database.get("host", ""), "5432"
        if match := re.fullmatch(r"\[(.*)\](?::(\d*))?|([^:]*):(\d*)", address):
            address, port = match[1] or match[3] or "", match[2] or match[4] or port
        return {"PGHOST": address or "127.0.0.1", "PGPORT": port, "PGUSER": database.get("user", ""),
                "PGPASSWORD": database.get("passwd", ""), "PGSSLMODE": database.get("ssl_mode") or "disable",
                "PGDATABASE": database.get("name", "").partition("?")[0]}

    def backup(self, settings: dict, binary: Path) -> Path:
        """With the service stopped: a restorable copy of the database, then Gitea's own full dump. Both are read
        with the service's rights and written to a folder only root can open."""
        folder = self.root / "backups" / ("before-update-" + time.strftime("%Y%m%d-%H%M%S", time.gmtime()))
        folder.mkdir(mode=0o700, parents=True)
        try:
            self._copy(settings, binary, folder)
        except BaseException:
            # A part of a backup restores nothing, takes the place of a whole one among those kept, and its size
            # is often why it failed.
            shutil.rmtree(folder, ignore_errors=True)
            raise
        return folder

    def _copy(self, settings: dict, binary: Path, folder: Path) -> None:
        database, user = self.database(settings), settings["user"]
        kind = database.get("db_type") or "sqlite3"
        if kind == "sqlite3":
            path = self.sqlite_path(database)
            for suffix in ("", "-wal", "-journal"):  # the last two exist when the service did not stop cleanly
                if not suffix or not self.run("test", "-e", path + suffix, user=user, check=False).returncode:
                    with (folder / f"database.sqlite3{suffix}").open("wb") as target:
                        self.run("cat", "--", path + suffix, user=user, stdout=target)
        elif kind == "postgres":
            with (folder / "database.pgdump").open("wb") as target:
                self.run("pg_dump", "--format=custom", user=user, stdout=target, environment=self.postgres(database))
        else:
            raise UpdateError(f"Automatic rollback knows SQLite and PostgreSQL, not {kind}. Nothing was changed.")
        with (folder / "dump.zip").open("wb") as target:
            self.run(str(binary), "dump", "--config", settings["app_ini"], "--type", "zip", "--file", "-",
                     "--skip-log", user=user, stdout=target)

    def restore_database(self, settings: dict, folder: Path) -> None:
        """Put the copy back, with the service's rights: PostgreSQL in one transaction, so all of it or nothing."""
        database, user = self.database(settings), settings["user"]
        if (folder / "database.sqlite3").exists():
            path = self.sqlite_path(database)
            # What the new release left beside its database must not be replayed into the old one.
            self.run("rm", "-f", "--", path + "-wal", path + "-shm", path + "-journal", user=user)
            for suffix in ("", "-wal", "-journal"):
                if (folder / f"database.sqlite3{suffix}").exists():
                    with (folder / f"database.sqlite3{suffix}").open("rb") as source:
                        self.run("tee", "--", path + suffix, user=user, stdin=source, stdout=subprocess.DEVNULL)
            return
        connection = self.postgres(database)
        with (folder / "database.pgdump").open("rb") as source, tempfile.NamedTemporaryFile("w") as entries:
            contents = self.run("pg_restore", "--list", user=user, stdin=source).stdout.splitlines()
            entries.write("\n".join(line for line in contents if not _KEPT_IN_PLACE.match(line)) + "\n")
            entries.flush()
            os.chmod(entries.name, 0o644)  # noqa: S103 - names of tables, for the service account to read
            source.seek(0)
            self.run("pg_restore", "--clean", "--if-exists", "--no-owner", "--no-privileges", "--single-transaction",
                     "--use-list", entries.name, "--dbname", connection["PGDATABASE"], user=user, stdin=source,
                     environment=connection)

    def prune(self, keep: int, protect: Path) -> None:
        folders = sorted((self.root / "backups").glob("before-update-*"), reverse=True)
        for folder in folders[keep:]:
            if folder != protect and folder.is_dir() and not folder.is_symlink():
                shutil.rmtree(folder)

    # Update

    def check(self) -> dict:
        settings = self.settings()
        source = Source(self.root, settings["urls"], self.signers())
        url, tag, _message = source.latest()
        return {"installed": settings["version"], "latest": tag, "source": url, "skipped_releases": source.skipped,
                "signature_checked": source.signers is not None,
                "update": (version_of(tag) or ()) > (version_of("v" + settings["version"]) or ())}

    def update(self, *, automatic: bool = False, allow_unsigned: bool = False) -> dict:
        """:meth:`_update`, one at a time."""
        with self.alone():
            return self._update(automatic=automatic, allow_unsigned=allow_unsigned)

    def _update(self, *, automatic: bool, allow_unsigned: bool) -> dict:
        """Install the newest release. An automatic run skips a release that was rolled back; one run by hand
        tries it again. Without trusted keys nothing is installed, unless the administrator accepted that."""
        settings, policy = self.settings(), self.policy()
        if automatic and not policy["enabled"]:
            return {"outcome": "disabled"}
        service = settings["service"]
        if automatic and self.run("systemctl", "is-active", "--quiet", service, check=False).returncode:
            return self.event("skipped", reason="The service was stopped on purpose.")
        if self.signers() is None and not (allow_unsigned or policy["unsigned"]):
            raise UpdateError(f"There are no trusted release keys ({self.config / 'allowed_signers'}), so nobody can "
                              "tell who made this release, and it would run on this server. Put the maintainers' keys "
                              "there, or add --allow-unsigned to accept unsigned releases. Nothing was changed.")
        source = Source(self.root, settings["urls"], self.signers())
        url, tag, message = source.latest()
        version, installed = tag.removeprefix("v"), settings["version"]
        if (version_of(tag) or ()) <= (version_of("v" + installed) or ()):
            # Never downgrade: Gitea's database migrations only go forward.
            return self.event("current", version=installed, latest=tag, skipped_releases=source.skipped)
        failed = _read(self.config / "failed.json", {})
        if automatic and failed.get("version") == version:
            return self.event("paused", version=version, reason=f"This release failed before: {failed.get('reason')}")
        kind = self.database(settings).get("db_type") or "sqlite3"
        if kind not in ("sqlite3", "postgres"):
            raise UpdateError(f"Automatic rollback knows SQLite and PostgreSQL, not {kind}. Nothing was changed.")
        machine = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(host.machine(), host.machine())
        asset = asset_name(tag, f"{host.system().lower()}-{machine}")
        release = self.root / "releases" / version
        release.mkdir(mode=0o755, parents=True, exist_ok=True)
        try:
            # Prepared next to the running release; the service keeps serving.
            download(url, tag, asset, expected_checksum(message, asset), release / "bananagit")
        except BaseException as error:
            shutil.rmtree(release, ignore_errors=True)
            self.event("failed", version=version, reason=_why(error))
            raise
        previous = (self.root / "current").resolve()
        self.run("systemctl", "stop", service)
        try:
            backup = self.backup(settings, previous)
        except BaseException as error:  # also Ctrl+C: the service must not stay off
            self.run("systemctl", "start", service)  # nothing was switched
            self.event("failed", version=version, reason=f"Backup failed: {_why(error)}")
            raise
        try:
            self.switch(version)
            self.run("systemctl", "start", service)  # the new binary migrates the database as it starts
            if not self.healthy(settings):
                raise UpdateError("The new release did not pass its health check.")
        except BaseException as error:
            self.run("systemctl", "stop", service, check=False)
            self.switch(previous.parent.name)
            if isinstance(error, Exception):  # stopped from outside says nothing about the release
                _write(self.config / "failed.json", {"version": version, "reason": str(error)[:2000]})
            try:
                self.restore_database(settings, backup)
            except Exception as problem:
                self.event("rollback_failed", version=version, restored_version=installed, backup=str(backup),
                           reason=_why(error), problem=str(problem)[:2000])
                raise UpdateError(f"The new release failed ({_why(error)}) and the database could not be put back "
                                  f"({problem}). The service is stopped; the copy is in {backup}. See \"Rolling back "
                                  "by hand\" in bananagit/docs/updating.md.") from error
            self.run("systemctl", "start", service)
            self.event("rolled_back", version=version, restored_version=installed, backup=str(backup),
                       reason=_why(error), healthy=self.healthy(settings))
            raise
        (self.config / "failed.json").unlink(missing_ok=True)
        _write(self.config / "settings.json", {**settings, "version": version})
        self.prune(int(policy["keep_backups"]), backup)
        # Keep the new release and the one that ran before it (the way back), whatever settings.json recorded.
        for old in (self.root / "releases").iterdir():
            if old.name not in {version, installed, previous.parent.name}:
                shutil.rmtree(old, ignore_errors=True)
        return self.event("complete", version=version, previous_version=installed, source=url, backup=str(backup),
                          skipped_releases=source.skipped)
