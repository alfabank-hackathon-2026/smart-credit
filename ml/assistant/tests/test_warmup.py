import json
import sys
import threading
from io import BytesIO
from pathlib import Path
from unittest.mock import MagicMock, Mock, patch
from urllib.error import HTTPError
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import server

from model_test_support import LocalInferenceTestCase


class WarmupTests(LocalInferenceTestCase):
    def test_vision_installer_only_downloads_missing_model(self):
        origin = "http://ollama:11434"
        missing = HTTPError(origin + "/api/show", 404, "missing", {}, BytesIO())
        with patch.multiple(server, LLM_BASE_URL=origin, ALLOWED_ORIGIN=origin), patch.object(
                server, "urlopen", side_effect=[missing, BytesIO(b'{"status":"success"}')]) as fetch:
            server.provision_vision_model(threading.Event())
        requests = [call.args[0] for call in fetch.call_args_list]
        self.assertEqual([req.full_url for req in requests], [origin + "/api/show", origin + "/api/pull"])
        self.assertEqual(json.loads(requests[1].data), {"model": "qwen2.5vl:3b", "stream": False})

        with patch.multiple(server, LLM_BASE_URL=origin, ALLOWED_ORIGIN=origin), patch.object(
                server, "urlopen", return_value=BytesIO()) as fetch:
            server.provision_vision_model(threading.Event())
        fetch.assert_called_once()
        self.assertEqual(fetch.call_args.args[0].full_url, origin + "/api/show")

    def test_vision_installer_rechecks_after_transient_failure(self):
        origin = "http://ollama:11434"
        stopping = Mock()
        stopping.is_set.return_value = False
        stopping.wait.return_value = False
        with patch.multiple(server, LLM_BASE_URL=origin, ALLOWED_ORIGIN=origin), patch.object(
                server, "urlopen", side_effect=[OSError("service unavailable"), BytesIO()]) as fetch:
            server.provision_vision_model(stopping)
        stopping.wait.assert_called_once_with(30)
        self.assertEqual([call.args[0].full_url for call in fetch.call_args_list], [origin + "/api/show"] * 2)

    def test_vision_installer_respects_deployment_and_route(self):
        origin = "http://ollama:11434"
        for settings in ({"LLM_BASE_URL": "http://host.docker.internal:11434"},
                         {"LLM_PROVIDER": "openai"}, {"ENABLED_ROUTES": {"guide"}}, {"GENERATION_ENABLED": False}):
            with self.subTest(settings=settings), patch.multiple(server, LLM_BASE_URL=origin, ALLOWED_ORIGIN=origin), \
                    patch.multiple(server, **settings), patch.object(server, "urlopen") as fetch:
                server.provision_vision_model(threading.Event())
                fetch.assert_not_called()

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
        response.__enter__.return_value.read.return_value = json.dumps({"model":server.LLM_MODEL, "message":{"content":json.dumps({"i":1})}}).encode()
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
