import json
import sys
import unittest
from pathlib import Path
from unittest.mock import MagicMock, patch
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import server

class WarmupTests(unittest.TestCase):
    def test_warmup_is_independent_of_user_deadline_and_keeps_model_loaded(self):
        response = MagicMock()
        response.__enter__.return_value.read.return_value = b'{"done": true}'
        with patch.object(server, "LLM_PROVIDER", "ollama"), patch.object(server, "LLM_MODEL", "qwen2.5:7b"), patch.object(server, "LLM_BASE_URL", "http://127.0.0.1:11434"), patch.object(server, "urlopen", return_value=response) as call:
            self.assertTrue(server.warm_model())
        request = call.call_args.args[0]
        self.assertEqual(json.loads(request.data), {"model":"qwen2.5:7b", "prompt":"", "keep_alive":-1, "stream":False})
        self.assertEqual(call.call_args.kwargs["timeout"], 180)

    def test_warmup_uses_same_cpu_thread_configuration_as_generation(self):
        response = MagicMock()
        response.__enter__.return_value.read.return_value = b'{"done":true}'
        with patch.object(server,"LLM_PROVIDER","ollama"),patch.object(server,"LLM_NUM_THREADS",4),patch.object(server,"urlopen",return_value=response) as call:
            self.assertTrue(server.warm_model())
        self.assertEqual(json.loads(call.call_args.args[0].data)["options"]["num_thread"],4)

    def test_generation_uses_configured_threads(self):
        response = MagicMock()
        response.__enter__.return_value.read.return_value = b'{"response":"{\"i\":1}"}'
        response.__enter__.return_value.read.return_value = json.dumps({"message":{"content":json.dumps({"i":1})}}).encode()
        with patch.object(server,"LLM_PROVIDER","ollama"),patch.object(server,"LLM_NUM_THREADS",4),patch.object(server,"urlopen",return_value=response) as call:
            server.generate_json("Select",{}, {"properties":{"i":{}}},5)
        self.assertEqual(json.loads(call.call_args.args[0].data)["options"]["num_thread"],4)

    def test_remote_provider_does_not_get_empty_warmup_calls(self):
        with patch.object(server, "LLM_PROVIDER", "openai"), patch.object(server, "urlopen") as call:
            self.assertFalse(server.warm_model())
        call.assert_not_called()

    def test_warmup_failure_does_not_crash_service(self):
        with patch.object(server, "LLM_PROVIDER", "ollama"), patch.object(server, "LLM_BASE_URL", "http://127.0.0.1:11434"), patch.object(server, "urlopen", side_effect=OSError("offline")):
            self.assertFalse(server.warm_model())

    def test_invalid_warmup_response_does_not_escape_background_task(self):
        for data in (b'[]', b'{"done": false}', b'not-json'):
            response = MagicMock()
            response.__enter__.return_value.read.return_value = data
            with self.subTest(data=data), patch.object(server, "LLM_PROVIDER", "ollama"), patch.object(server, "LLM_BASE_URL", "http://127.0.0.1:11434"), patch.object(server, "urlopen", return_value=response):
                self.assertFalse(server.warm_model())
