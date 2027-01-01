"""Tests of the BananaGit updater: ``python3 -m unittest bananagit.updater.test_updater`` from the repository root.

They need Git and nothing else: no network, no systemd, no Gitea.
"""

from __future__ import annotations

import hashlib
import json
import os
import pwd
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from .manager import _KEPT_IN_PLACE, Manager, _ini_value
from .release import Source, UpdateError, asset_name, download, expected_checksum, valid_url, version_of


def git(*arguments: str, cwd: Path) -> str:
    return subprocess.run(["git", *arguments], cwd=cwd, check=True, capture_output=True, text=True,
                          env={"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1", "HOME": str(cwd),
                               "PATH": "/usr/bin:/bin", "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.org",
                               "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.org"}).stdout


class Names(unittest.TestCase):
    def test_release_tags_have_four_numbers(self):
        self.assertEqual(version_of("v28.5.0.1"), (28, 5, 0, 1))
        for tag in ("v28.5.0", "v28.5.0.1-rc1", "28.5.0.1", "latest"):
            self.assertIsNone(version_of(tag), tag)
        self.assertLess(version_of("v28.5.0.2"), version_of("v28.5.0.10"))

    def test_sources_are_https_without_credentials(self):
        self.assertEqual(valid_url("https://github.com/BananaSuite/BananaGit.git/"),
                         "https://github.com/BananaSuite/BananaGit.git")
        for url in ("http://github.com/x.git", "https://user:secret@github.com/x.git", "https://h/../x", "/srv/x.git"):
            with self.assertRaises(UpdateError, msg=url):
                valid_url(url)

    def test_the_tag_message_names_each_binary_checksum(self):
        message = f"BananaGit 28.5.0.1\n\nsha256 {'a' * 64}  bananagit-28.5.0.1-linux-amd64\n"
        self.assertEqual(asset_name("v28.5.0.1", "linux-amd64"), "bananagit-28.5.0.1-linux-amd64")
        self.assertEqual(expected_checksum(message, "bananagit-28.5.0.1-linux-amd64"), "a" * 64)
        with self.assertRaises(UpdateError):
            expected_checksum(message, "bananagit-28.5.0.1-linux-arm64")


class Tags(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.work = self.tmp / "work"
        self.work.mkdir()
        git("init", "--quiet", "-b", "main", cwd=self.work)
        git("commit", "--quiet", "--allow-empty", "-m", "28.5.0.1", cwd=self.work)
        self.source = Source(self.tmp / "root", ["https://example.org/BananaGit.git"], None)
        self.source.initialize()

    def test_a_release_is_an_annotated_tag_for_its_own_name(self):
        git("tag", "-a", "-m", "BananaGit 28.5.0.1", "v28.5.0.1", cwd=self.work)
        self.assertIn("BananaGit 28.5.0.1", self.source.verify(str(self.work), "v28.5.0.1"))
        git("tag", "v28.5.0.2", cwd=self.work)
        with self.assertRaisesRegex(UpdateError, "lightweight"):
            self.source.verify(str(self.work), "v28.5.0.2")
        # The signed object of one release pushed under a higher name releases nothing.
        git("tag", "v28.5.0.9", "v28.5.0.1", cwd=self.work)
        with self.assertRaisesRegex(UpdateError, "another name"):
            self.source.verify(str(self.work), "v28.5.0.9")

    def test_with_signers_an_unsigned_release_is_refused(self):
        signers = self.tmp / "allowed_signers"
        signers.write_text("maintainer@example.org ssh-ed25519 AAAA\n")
        source = Source(self.tmp / "root", ["https://example.org/BananaGit.git"], signers)
        git("tag", "-a", "-m", "BananaGit 28.5.0.1", "v28.5.0.1", cwd=self.work)
        with self.assertRaisesRegex(UpdateError, "not SSH-signed"):
            source.verify(str(self.work), "v28.5.0.1")


class Download(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        folder = self.tmp / "BananaGit/releases/download/v28.5.0.1"
        folder.mkdir(parents=True)
        self.binary = b"\x7fELF a binary"
        (folder / "bananagit-28.5.0.1-linux-amd64").write_bytes(self.binary)
        self.url = (self.tmp / "BananaGit.git").as_uri()

    def test_the_binary_must_match_the_signed_checksum(self):
        target = self.tmp / "bananagit"
        digest = hashlib.sha256(self.binary).hexdigest()
        download(self.url, "v28.5.0.1", "bananagit-28.5.0.1-linux-amd64", digest, target)
        self.assertEqual(target.read_bytes(), self.binary)
        self.assertTrue(target.stat().st_mode & 0o111)
        with self.assertRaisesRegex(UpdateError, "does not match"):
            download(self.url, "v28.5.0.1", "bananagit-28.5.0.1-linux-amd64", "0" * 64, target)
        self.assertFalse(target.exists(), "a binary that does not match is not left behind")


class Update(unittest.TestCase):
    """The update itself, with the service, the backup and the download replaced."""

    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        (self.root / "config").mkdir()
        for version in ("28.4.0.1", "28.5.0.1"):
            (self.root / "releases" / version).mkdir(parents=True)
            (self.root / "releases" / version / "bananagit").write_text(version)
        (self.root / "current").symlink_to(Path("releases/28.5.0.1/bananagit"))
        (self.root / "config/allowed_signers").write_text("maintainer@example.org ssh-ed25519 AAAA\n")
        self.manager = Manager(self.root)
        self.backup = self.root / "backups/before-update-1"
        self.backup.mkdir(parents=True)
        message = f"sha256 {'a' * 64}  bananagit-28.5.0.2-linux-amd64\nsha256 {'a' * 64}  bananagit-28.5.0.2-linux-arm64"
        patches = [
            mock.patch.object(Source, "latest", lambda source: ("https://example.org/BananaGit.git", "v28.5.0.2",
                                                                message)),
            mock.patch("bananagit.updater.manager.download",
                       lambda url, tag, asset, digest, destination: destination.write_text("28.5.0.2")),
            mock.patch.object(Manager, "run", lambda manager, *command, **options: subprocess.CompletedProcess(command, 0)),
            mock.patch.object(Manager, "database", lambda manager, settings: {"db_type": "sqlite3", "path": "x"}),
            mock.patch.object(Manager, "backup", lambda manager, settings, binary: self.backup),
            mock.patch("bananagit.updater.manager.host.system", lambda: "Linux"),
            mock.patch("bananagit.updater.manager.host.machine", lambda: "x86_64"),
        ]
        for patch in patches:
            patch.start()
            self.addCleanup(patch.stop)

    def test_an_update_keeps_the_release_that_ran_before_even_when_none_was_recorded(self):
        with mock.patch.object(Manager, "healthy", lambda manager, settings: True):
            result = self.manager.update()
        self.assertEqual(result["outcome"], "complete")
        self.assertEqual(Path(self.root / "current").resolve().parent.name, "28.5.0.2")
        # settings.json had no version: the running 28.5.0.1 is still the way back; older ones go.
        self.assertEqual(sorted(path.name for path in (self.root / "releases").iterdir()), ["28.5.0.1", "28.5.0.2"])
        self.assertEqual(json.loads((self.root / "config/settings.json").read_text())["version"], "28.5.0.2")

    def test_a_release_that_fails_its_health_check_is_rolled_back(self):
        restored = []
        with mock.patch.object(Manager, "healthy", lambda manager, settings: False), \
                mock.patch.object(Manager, "restore_database", lambda manager, settings, folder: restored.append(folder)), \
                self.assertRaisesRegex(UpdateError, "health check"):
            self.manager.update()
        self.assertEqual(Path(self.root / "current").resolve().parent.name, "28.5.0.1")
        self.assertEqual(restored, [self.backup])
        failed = json.loads((self.root / "config/failed.json").read_text())
        self.assertEqual(failed["version"], "28.5.0.2")
        # An automatic update does not try the same release again by itself.
        policy = self.root / "config/updates.json"
        policy.write_text(json.dumps({"enabled": True}))
        with mock.patch.object(Manager, "healthy", lambda manager, settings: True):
            self.assertEqual(self.manager.update(automatic=True)["outcome"], "paused")
            # Run by hand, once the cause is fixed, it is tried again.
            self.assertEqual(self.manager.update()["outcome"], "complete")
        self.assertFalse((self.root / "config/failed.json").exists())

    def test_nothing_is_installed_without_trusted_keys_unless_that_was_accepted(self):
        (self.root / "config/allowed_signers").unlink()
        with mock.patch.object(Manager, "healthy", lambda manager, settings: True):
            with self.assertRaisesRegex(UpdateError, "no trusted release keys"):
                self.manager.update()
            (self.root / "config/updates.json").write_text(json.dumps({"enabled": True}))
            with self.assertRaisesRegex(UpdateError, "no trusted release keys"):
                self.manager.update(automatic=True)
            self.assertEqual(Path(self.root / "current").resolve().parent.name, "28.5.0.1")
            self.assertFalse((self.root / "releases/28.5.0.2").exists(), "not even downloaded")
            self.assertEqual(self.manager.update(allow_unsigned=True)["outcome"], "complete")

    def test_the_standing_choice_for_unsigned_releases_is_kept(self):
        (self.root / "config/allowed_signers").unlink()
        (self.root / "config/updates.json").write_text(json.dumps({"enabled": True, "unsigned": True}))
        with mock.patch.object(Manager, "healthy", lambda manager, settings: True):
            self.assertEqual(self.manager.update(automatic=True)["outcome"], "complete")

    def test_a_rollback_that_fails_says_so_and_leaves_the_service_stopped(self):
        commands = []

        def run(manager, *command, **options):
            commands.append(command)
            return subprocess.CompletedProcess(command, 0)

        def restore(manager, settings, folder):
            raise UpdateError("pg_restore failed: no connection")

        with mock.patch.object(Manager, "healthy", lambda manager, settings: False), \
                mock.patch.object(Manager, "restore_database", restore), mock.patch.object(Manager, "run", run), \
                self.assertRaisesRegex(UpdateError, "could not be put back.*no connection.*The service is stopped"):
            self.manager.update()
        self.assertEqual(commands[-1], ("systemctl", "stop", "bananagit"))
        self.assertEqual(json.loads((self.root / "config/failed.json").read_text())["version"], "28.5.0.2")
        last = json.loads((self.root / "config/history.jsonl").read_text().splitlines()[-1])
        self.assertEqual((last["outcome"], last["backup"]), ("rollback_failed", str(self.backup)))

    def test_an_interrupted_update_leaves_the_old_release_running(self):
        """Ctrl+C, or systemd's time limit: in the backup, and while waiting for the new release."""
        commands, restored = [], []

        def run(manager, *command, **options):
            commands.append(command)
            return subprocess.CompletedProcess(command, 0)

        def interrupt(*_arguments):
            raise KeyboardInterrupt

        with mock.patch.object(Manager, "run", run), \
                mock.patch.object(Manager, "restore_database", lambda manager, settings, folder: restored.append(folder)):
            with mock.patch.object(Manager, "backup", interrupt), self.assertRaises(KeyboardInterrupt):
                self.manager.update()
            self.assertEqual((commands[-1], restored), (("systemctl", "start", "bananagit"), []))
            with mock.patch.object(Manager, "healthy", mock.Mock(side_effect=[KeyboardInterrupt, True])), \
                    self.assertRaises(KeyboardInterrupt):
                self.manager.update()
        self.assertEqual((commands[-1], restored), (("systemctl", "start", "bananagit"), [self.backup]))
        self.assertEqual(Path(self.root / "current").resolve().parent.name, "28.5.0.1")
        self.assertFalse((self.root / "config/failed.json").exists(), "the release itself did not fail")
        last = json.loads((self.root / "config/history.jsonl").read_text().splitlines()[-1])
        self.assertEqual((last["outcome"], last["reason"]), ("rolled_back", "The update was interrupted."))

    def test_one_update_at_a_time(self):
        with self.manager.alone():
            with self.assertRaisesRegex(UpdateError, "Another update is running"):
                Manager(self.root).update()
            self.assertFalse((self.root / "releases/28.5.0.2").exists())
        with mock.patch.object(Manager, "healthy", lambda manager, settings: True):
            self.assertEqual(self.manager.update()["outcome"], "complete", "the lock ends with the update")

    def test_never_a_downgrade(self):
        (self.root / "config/settings.json").write_text(json.dumps({"version": "28.5.0.3"}))
        self.assertEqual(self.manager.update()["outcome"], "current")


class Mistakes(unittest.TestCase):
    """What an administrator may have written wrong is named; it used to end in a traceback."""

    def setUp(self):
        self.manager = Manager(Path(tempfile.mkdtemp()))
        self.manager.config.mkdir()

    def test_settings_that_are_not_json(self):
        for text in ('{"version": "28.5.0.1",}', "[1]", '"x"', "\x00"):
            (self.manager.config / "settings.json").write_text(text)
            with self.assertRaisesRegex(UpdateError, "settings.json is not a JSON object", msg=text):
                self.manager.settings()

    def test_an_account_that_does_not_exist(self):
        with self.assertRaisesRegex(UpdateError, "no account 'nobody-here'"):
            self.manager.run("true", user="nobody-here")

    def test_an_answer_that_is_no_health_report(self):
        answers = [b"[]", b'{"state": 1}', b"null", b"<html>", b'{"status": "pass"}']

        def urlopen(url, timeout):
            response = mock.MagicMock(status=200)
            response.__enter__.return_value = mock.Mock(status=200, read=lambda *_: answers.pop(0))
            return response

        with mock.patch("bananagit.updater.manager.urllib.request.urlopen", urlopen), \
                mock.patch("bananagit.updater.manager.time.sleep"):
            self.assertTrue(self.manager.healthy({"health_timeout": 30, "health_url": "http://127.0.0.1:3000/"}))
        self.assertEqual(answers, [])


class Database(unittest.TestCase):
    """How app.ini and the database are read: with the rights of the service, never with root's."""

    def test_values_are_read_as_gitea_reads_them(self):
        for written, value in (("plain", "plain"), ("a b ; comment", "a b"), ("`a#b;c`", "a#b;c"), ('"quoted"', "quoted"),
                               ('"""x`y"""', "x`y"), ("", ""), (None, "")):
            self.assertEqual(_ini_value(written), value, written)

    def test_the_postgres_connection_is_the_one_of_the_service(self):
        for written, expected in (("127.0.0.1:5433", ("127.0.0.1", "5433")), ("db.example.org", ("db.example.org", "5432")),
                                  ("[::1]:5433", ("::1", "5433")), ("[::1]", ("::1", "5432")), ("::1", ("::1", "5432")),
                                  ("/run/postgresql", ("/run/postgresql", "5432")), ("", ("127.0.0.1", "5432")),
                                  ("/run/pg:5433", ("/run/pg", "5433"))):
            connection = Manager.postgres({"host": written, "name": "gitea?x=y", "user": "git", "passwd": "p"})
            self.assertEqual((connection["PGHOST"], connection["PGPORT"]), expected, written)
            self.assertEqual((connection["PGDATABASE"], connection["PGPASSWORD"]), ("gitea", "p"))

    def test_extensions_and_schemas_are_not_dropped_by_a_rollback(self):
        for line in ("2; 3079 16385 EXTENSION - pg_trgm ", "3900; 0 0 COMMENT - EXTENSION pg_trgm ",
                     "6; 2615 16386 SCHEMA - gitea gitea", "3901; 0 0 ACL - SCHEMA public postgres"):
            self.assertTrue(_KEPT_IN_PLACE.match(line), line)
        for line in ("215; 1259 16390 TABLE public repository gitea", "3700; 0 16390 TABLE DATA public repository gitea",
                     "3500; 1259 16400 INDEX public EXTENSION_x gitea"):
            self.assertFalse(_KEPT_IN_PLACE.match(line), line)

    def test_every_command_on_the_database_runs_as_the_service(self):
        root = Path(tempfile.mkdtemp())
        for kind, database in (("sqlite3", "PATH = /srv/gitea.db"), ("postgres", "HOST = db\nNAME = gitea\nPASSWD = `s3#cret`")):
            calls = []

            def run(manager, *command, user=None, stdout=None, environment=None, **options):
                calls.append((command, user))
                self.assertNotIn("s3#cret", " ".join(command), "no password on a command line")
                return subprocess.CompletedProcess(command, 0, f"[database]\n  DB_TYPE = {kind}\n{database}\n"  # noqa: B023
                                                   if command[-1] == "/etc/app.ini" else "")

            with mock.patch.object(Manager, "run", run), mock.patch("bananagit.updater.manager.time.strftime",
                                                                    lambda *arguments: kind):  # noqa: B023
                manager = Manager(root)
                settings = {"app_ini": "/etc/app.ini", "user": "git"}
                folder = manager.backup(settings, Path("/opt/bananagit/current"))
                self.assertEqual(folder.stat().st_mode & 0o777, 0o700)
                manager.restore_database(settings, folder)
            self.assertTrue(calls)
            self.assertEqual({user for _command, user in calls}, {"git"}, calls)


@unittest.skipUnless(os.geteuid() == 0, "needs root, to run commands as another account")
class ServiceRights(unittest.TestCase):
    """The same with real files and a real second account: what the service plants does not reach root's files."""

    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root)
        self.root.chmod(0o755)
        account = pwd.getpwnam("nobody")
        self.home = self.root / "service"
        self.home.mkdir()
        self.secret = self.root / "secret"
        self.secret.write_text("root only")
        self.secret.chmod(0o600)
        self.binary = self.root / "bananagit"
        self.binary.write_text("#!/bin/sh\nid -un\n")
        self.binary.chmod(0o755)
        self.database = self.home / "gitea.db"
        self.database.write_text("before")
        self.ini = self.home / "app.ini"
        self.ini.write_text(f"[database]\nDB_TYPE = sqlite3\nPATH = {self.database}\n")
        for path in (self.home, self.database, self.ini):
            os.chown(path, account.pw_uid, account.pw_gid)
        self.settings = {"app_ini": str(self.ini), "user": "nobody"}
        self.manager = Manager(self.root)

    def assert_untouched(self):
        self.assertEqual((self.secret.read_text(), self.secret.stat().st_uid), ("root only", 0))

    def test_backup_and_rollback(self):
        folder = self.manager.backup(self.settings, self.binary)
        self.assertEqual((folder / "dump.zip").read_text(), "nobody\n", "dump runs as the service, into root's folder")
        self.assertEqual({(path.stat().st_uid, path.name) for path in (folder, *folder.iterdir())},
                         {(0, folder.name), (0, "database.sqlite3"), (0, "dump.zip")})
        self.database.write_text("migrated")
        (self.home / "gitea.db-wal").write_text("of the new release")
        self.manager.restore_database(self.settings, folder)
        self.assertEqual(self.database.read_text(), "before")
        self.assertEqual(self.database.stat().st_uid, pwd.getpwnam("nobody").pw_uid)
        self.assertFalse((self.home / "gitea.db-wal").exists())

    def test_a_backup_that_fails_leaves_no_part_behind(self):
        self.binary.write_text("#!/bin/sh\nhead -c 100000 /dev/zero\necho No space left on device >&2\nexit 1\n")
        with self.assertRaisesRegex(UpdateError, "No space left"):
            self.manager.backup(self.settings, self.binary)
        self.assertEqual(list((self.root / "backups").iterdir()), [])

    def test_a_link_in_place_of_the_database_is_not_followed_with_roots_rights(self):
        folder = self.manager.backup(self.settings, self.binary)
        self.database.unlink()
        self.database.symlink_to(self.secret)
        with self.assertRaisesRegex(UpdateError, "tee failed"):
            self.manager.restore_database(self.settings, folder)
        self.assert_untouched()
        with self.assertRaisesRegex(UpdateError, "cat failed"):
            shutil.rmtree(folder)
            self.manager.backup(self.settings, self.binary)
        self.assert_untouched()

    def test_app_ini_cannot_name_a_file_of_root(self):
        self.ini.write_text(f"[database]\nDB_TYPE = sqlite3\nPATH = {self.secret}\n")
        with self.assertRaisesRegex(UpdateError, "cat failed"):
            self.manager.backup(self.settings, self.binary)
        self.ini.unlink()
        self.ini.symlink_to(self.secret)
        with self.assertRaisesRegex(UpdateError, "cat failed"):
            self.manager.database(self.settings)
        self.assert_untouched()


if __name__ == "__main__":
    unittest.main()
