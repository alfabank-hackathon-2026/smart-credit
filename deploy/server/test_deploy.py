import io
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import deploy


class ArchiveTests(unittest.TestCase):
    @unittest.skipUnless(shutil.which("docker"), "requires Docker Compose CLI")
    def test_release_compose_provisions_all_event_topics(self):
        repo = Path(__file__).resolve().parents[2]
        command = ["docker", "compose", "--env-file", ".env.example", "-f", "deploy/docker-compose.yml",
                   "-f", "deploy/compose.observability.yml", "-f", "deploy/server/compose.server.yml",
                   "-f", "deploy/server/compose.final.yml",
                   "config", "--format", "json"]
        environment = {**os.environ, "DEPLOY_ROOT": "/opt/smart-credit-final", "RELEASE_DIR": str(repo),
                       "RELEASE_TAG": "test", "AGENT_DATABASE_URL": "postgres://fixture.test/agent"}
        services = json.loads(subprocess.check_output(command, cwd=repo, env=environment))["services"]
        client, agent = services["client-service"], services["agent-service"]
        self.assertEqual(client["environment"]["CLIENT_PARTNER_AGENT_URL"], "http://agent-service:8084")
        self.assertTrue(client["environment"]["CLIENT_PARTNER_JWT_KEY_ID"])
        self.assertEqual(client["environment"]["CLIENT_PARTNER_JWT_KEY_ID"],
                         agent["environment"]["AGENT_PARTNER_CLIENT_KEY_ID"])
        for service, key, filename in ((client, "CLIENT_PARTNER_JWT_PRIVATE_KEY_PATH", "private.pem"),
                                       (agent, "AGENT_PARTNER_CLIENT_PUBLIC_KEY_PATH", "public.pem")):
            mount, = [v for v in service["volumes"] if v["target"] == service["environment"][key]]
            self.assertEqual(mount["source"], f"/opt/smart-credit-final/shared/client-partner-identity/{filename}")
            self.assertTrue(mount["read_only"])
        initializer = services["kafka-topics"]
        self.assertEqual(initializer["depends_on"]["kafka"]["condition"], "service_healthy")
        for name in ("bank-service", "client-service", "agent-service"):
            self.assertEqual(services[name]["depends_on"]["kafka-topics"]["condition"],
                             "service_completed_successfully")
        self.assertCountEqual(initializer["command"], [
            "client.events", "bank.events", "client.assistance.events", "agent.events",
            "partner.origination.agent", "partner.origination.client", "partner.intake.bank", "partner.intake.client",
            "partner.settlements.bank", "partner.settlements.agent", "partner.counteroffer.bank",
            "partner.counteroffer.client", "partner.counteroffer.agent", "partner.counteroffer.decisions",
        ])

    def test_default_model_rpc_and_delivery_budgets_are_nested(self):
        repo = Path(__file__).resolve().parents[2]
        defaults = deploy.read_env(repo / ".env.example")
        seconds = lambda key: float(defaults[key].removesuffix("s"))
        self.assertEqual(seconds("ASSISTANT_HELP_TIMEOUT"), 70)
        self.assertEqual(seconds("BANK_ASSISTANT_TIMEOUT"), 70)
        for key in ("BANK_HTTP_WRITE_TIMEOUT", "CLIENT_HTTP_WRITE_TIMEOUT"):
            self.assertGreater(seconds(key), seconds("ASSISTANT_HELP_TIMEOUT"))
            self.assertEqual(seconds(key), 90)
        for name in ("web", "client", "backoffice"):
            config = (repo / "deploy/nginx" / (name + ".conf")).read_text()
            self.assertIn("proxy_read_timeout 95s;", config)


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
                self.assertIn("proxy_read_timeout 95s;", content)
                self.assertIn("proxy_send_timeout 95s;", content)
                self.assertEqual(stat.S_IMODE((server / name).stat().st_mode), 0o644)
            self.assertIn("proxy_set_header X-Forwarded-Proto https;", (server / "web.conf").read_text())
            self.assertFalse((server / "gateway.conf").exists())
            self.assertEqual((server / "compose.yml").read_text(), f"release: {release}\ntag: smoke-release\n")
            self.assertIn("export RELEASE_TAG=smoke-release\n", wrapper.read_text())
            self.assertTrue(wrapper.stat().st_mode & stat.S_IXUSR)

    def test_agent_identity_is_reused_and_mismatches_rejected(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder) / "identity"
            deploy.ensure_agent_identity(directory)
            private = (directory / "private.pem").read_bytes()
            self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o700)
            deploy.ensure_agent_identity(directory)
            self.assertEqual((directory / "private.pem").read_bytes(), private)
            public = directory / "public.pem"
            public.chmod(0o600)
            public.write_text("mismatched")
            with self.assertRaisesRegex(RuntimeError, "do not match"):
                deploy.ensure_agent_identity(directory)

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

    def test_final_first_release_migrates_and_seeds_before_switching(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            shared = root / "shared"
            shared.mkdir()
            (shared / "runtime.env").touch()
            (root / "releases").mkdir()
            state = root / "deploy-state.json"
            compose = root / "test-compose"
            events = []

            def run(args, **kwargs):
                if args[:3] == [compose, "--profile", "tools"]:
                    self.assertEqual(args, [compose, "--profile", "tools", "build"])
                    events.append("build")
                elif "goose" in str(args[-1]):
                    events.append(next(part for part in str(args[-1]).split() if part.startswith("/migrations/")))
                elif args[:2] == [compose, "up"]:
                    events.append("switch")
                elif args[0] == "python3":
                    self.assertFalse((root / "current").exists())
                    events.append("smoke")

            previous_mask = os.umask(0o077)
            try:
                with patch.multiple(deploy, ROOT=root, SHARED=shared, STATE=state, INSTALL=Path(__file__).resolve().parent,
                                    logfile=None, settings={}), patch.dict(os.environ), \
                        patch.object(deploy, "initialize_final"), patch.object(deploy, "extract_source"), \
                        patch.object(deploy, "prepare", return_value=compose), patch.object(deploy, "phase"), \
                        patch.object(deploy, "prepare_final_infra") as infra, \
                        patch.object(deploy, "seed_final_demo", side_effect=lambda *_: events.append("seed")), \
                        patch.object(deploy, "backup", side_effect=lambda *_: events.append("backup") or "backup"), \
                        patch.object(deploy.shutil, "disk_usage", return_value=SimpleNamespace(free=16 * 1024**3)), \
                        patch.object(deploy, "run", side_effect=run):
                    sha = "a" * 40
                    deploy.deploy(None, sha, final=True)
                    deploy.deploy(None, sha, final=True)
            finally:
                os.umask(previous_mask)
            infra.assert_called_once_with(compose, True)
            self.assertEqual(events, ["build", "/migrations/auth", "/migrations/client", "/migrations/bank",
                                      "/migrations/agent", "seed", "switch", "smoke", "backup"])
            release = json.loads(state.read_text())
            self.assertEqual(release["status"], "healthy")
            self.assertEqual((root / "current").resolve(), Path(release["active_release"]).resolve())

    def test_failed_switch_restores_previous_release_with_forward_migrations_retained(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder).resolve()
            shared = root / "shared"
            shared.mkdir()
            (shared / "runtime.env").touch()
            previous = root / "releases" / "previous"
            previous_compose = previous / ".server" / "compose"
            previous_compose.parent.mkdir(parents=True)
            previous_compose.touch()
            (root / "current").symlink_to(previous)
            state = root / "deploy-state.json"
            state.write_text(json.dumps({"active_sha": "b" * 40, "status": "healthy"}))
            compose = root / "test-compose"
            commands = []

            def run(args, **kwargs):
                commands.append(args)
                if args[:2] == [compose, "up"]:
                    raise RuntimeError("new release failed to start")

            with patch.multiple(deploy, ROOT=root, SHARED=shared, STATE=state, INSTALL=Path(__file__).resolve().parent,
                                logfile=None, settings={}), patch.dict(os.environ), \
                    patch.object(deploy, "initialize_final"), patch.object(deploy, "extract_source"), \
                    patch.object(deploy, "prepare", return_value=compose), patch.object(deploy, "phase"), \
                    patch.object(deploy, "prepare_final_infra"), patch.object(deploy, "backup", return_value="backup"), \
                    patch.object(deploy.shutil, "disk_usage", return_value=SimpleNamespace(free=16 * 1024**3)), \
                    patch.object(deploy, "run", side_effect=run):
                with self.assertRaisesRegex(RuntimeError, "new release failed to start"):
                    deploy.deploy_locked(None, "a" * 40, final=True)

            self.assertEqual(commands[-2:], [
                [compose, "up", "-d", "--no-build", "--wait", "--wait-timeout", "180"],
                [previous_compose, "up", "-d", "--no-build", "--wait", "--wait-timeout", "180"],
            ])
            result = json.loads(state.read_text())
            self.assertEqual(result["status"], "failed")
            self.assertEqual(result["active_sha"], "b" * 40)
            self.assertEqual(result["rollback"], "previous images healthy; forward migrations retained")
            self.assertEqual((root / "current").resolve(), previous)


if __name__ == "__main__":
    unittest.main()
