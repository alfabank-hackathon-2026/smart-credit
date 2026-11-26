import io
import os
from pathlib import Path
import stat
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import deploy


class ArchiveTests(unittest.TestCase):
    def test_prepare_renders_separate_gateways_and_keeps_https_forwarding(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            release, shared, installed = (root / name for name in ("release", "shared", "installed"))
            nginx = release / "deploy/nginx"
            nginx.mkdir(parents=True)
            installed.mkdir()
            shared.mkdir()
            (installed / "compose.server.yml").write_text("release: ${RELEASE_DIR}\ntag: ${RELEASE_TAG}\n")
            for name in ("web.conf", "client.conf", "backoffice.conf"):
                (nginx / name).write_text("proxy_read_timeout 30s;\nproxy_send_timeout 30s;\n"
                                         "proxy_set_header X-Real-IP $remote_addr;\n"
                                         "proxy_set_header X-Forwarded-Proto $scheme;\n")
            with patch.object(deploy, "SHARED", shared), patch.object(deploy, "INSTALL", installed), \
                    patch.object(deploy, "merge_env"):
                wrapper = deploy.prepare(release, "smoke-release")
            server = release / ".server"
            for name in ("client-gateway.conf", "backoffice-gateway.conf", "web.conf"):
                content = (server / name).read_text()
                self.assertIn("proxy_read_timeout 65s;", content)
                self.assertIn("proxy_send_timeout 65s;", content)
                self.assertEqual(stat.S_IMODE((server / name).stat().st_mode), 0o644)
            self.assertIn("proxy_set_header X-Forwarded-Proto https;", (server / "web.conf").read_text())
            self.assertFalse((server / "gateway.conf").exists())
            self.assertEqual((server / "compose.yml").read_text(), f"release: {release}\ntag: smoke-release\n")
            self.assertTrue(wrapper.stat().st_mode & stat.S_IXUSR)

    def test_s3_credentials_are_generated_once_and_not_logged(self):
        defaults = {"CLIENT_S3_ACCESS_KEY": "smart-credit-local", "CLIENT_S3_SECRET_KEY": "local-example-secret"}
        first = deploy.s3_credentials(defaults, {})
        self.assertNotEqual(first["CLIENT_S3_SECRET_KEY"], defaults["CLIENT_S3_SECRET_KEY"])
        self.assertEqual(deploy.s3_credentials(defaults, first), first)
        with patch.object(deploy, "settings", first):
            self.assertEqual(deploy.redact(first["CLIENT_S3_ACCESS_KEY"]), "[REDACTED]")

    def test_s3_credentials_reject_partial_demo_and_missing_external_keys(self):
        defaults = {"CLIENT_S3_ACCESS_KEY": "smart-credit-local", "CLIENT_S3_SECRET_KEY": "local-example-secret"}
        for existing in ({"CLIENT_S3_ACCESS_KEY": "custom"}, defaults,
                         {"CLIENT_S3_ENDPOINT": "https://external.example"}):
            with self.subTest(existing=existing), self.assertRaises(RuntimeError):
                deploy.s3_credentials(defaults, existing)

    def archive(self, folder, name="proto/generated/file.py", revision="a" * 40):
        path = folder / "source.tar"
        with tarfile.open(path, "w", pax_headers={"comment": revision}) as archive:
            entry = tarfile.TarInfo(name)
            content = b"# generated source\n"
            entry.mode, entry.size = 0o644, len(content)
            archive.addfile(entry, io.BytesIO(content))
        return path

    def test_non_root_images_can_read_extracted_source(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            archive = self.archive(root)
            previous = os.umask(0o077)
            try:
                deploy.extract_source(archive, root / "release", "a" * 40)
                self.assertEqual(stat.S_IMODE((root / "release/proto/generated").stat().st_mode), 0o755)
                self.assertEqual(os.umask(0o077), 0o077)
            finally:
                os.umask(previous)

    def test_wrong_revision_is_rejected_before_extraction(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            with self.assertRaisesRegex(RuntimeError, "revision"):
                deploy.extract_source(self.archive(root), root / "release", "b" * 40)
            self.assertFalse((root / "release").exists())

    def test_archive_cannot_escape_release_directory(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            with self.assertRaises(tarfile.FilterError):
                deploy.extract_source(self.archive(root, "../escaped"), root / "release", "a" * 40)
            self.assertFalse((root / "escaped").exists())

    def test_patches_keep_source_readable_and_are_idempotent(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            source = root / "file.py"
            source.write_text("before\n")
            source.chmod(0o644)
            patch = root / "change.patch"
            patch.write_text("--- a/file.py\n+++ b/file.py\n@@ -1 +1 @@\n-before\n+after\n")
            previous = os.umask(0o077)
            try:
                deploy.apply_patches(root, [patch])
                self.assertEqual(stat.S_IMODE(source.stat().st_mode), 0o644)
                deploy.apply_patches(root, [patch])
                self.assertEqual(source.read_text(), "after\n")
                self.assertEqual(os.umask(0o077), 0o077)
            finally:
                os.umask(previous)


if __name__ == "__main__":
    unittest.main()
