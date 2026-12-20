"""Tests of the BananaGit updater: ``python3 -m unittest bananagit.updater.test_updater`` from the repository root.

They need Git and nothing else: no network, no systemd, no Gitea.
"""

from __future__ import annotations

import hashlib
import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from .manager import Manager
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

    def test_never_a_downgrade(self):
        (self.root / "config/settings.json").write_text(json.dumps({"version": "28.5.0.3"}))
        self.assertEqual(self.manager.update()["outcome"], "current")


if __name__ == "__main__":
    unittest.main()
