"""Deterministic local inference settings for tests with mocked HTTP calls."""

import unittest
from unittest.mock import patch


class LocalInferenceTestCase(unittest.TestCase):
    def setUp(self):
        import server
        from help.routes import GENERATION_ROUTES

        settings = patch.multiple(
            server,
            GENERATION_ENABLED=True,
            ENABLED_ROUTES=GENERATION_ROUTES,
            LLM_PROVIDER="ollama",
            LLM_MODEL=server.APPROVED_MODEL,
            LLM_BASE_URL="http://127.0.0.1:11434",
            ALLOWED_ORIGIN="http://127.0.0.1:11434",
            LLM_STREAM=False,
            LLM_THINK=None,
            LLM_NUM_THREADS=0,
        )
        self.addCleanup(settings.stop)
        settings.start()
