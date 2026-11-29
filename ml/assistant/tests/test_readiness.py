import sys
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import threading
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import Mock,patch,MagicMock
import grpc
import server
from readiness import register_readiness,check_ready
from test_help import request,Context,CATALOG,NOW
from help.service import HelpService
from proto.assistant import help_pb2

from model_test_support import LocalInferenceTestCase


class ReadinessTests(LocalInferenceTestCase):
    def test_listener_is_not_ready_until_model_warmup_finishes(self):
        ready=threading.Event()
        rpc=grpc.server(ThreadPoolExecutor(max_workers=1))
        register_readiness(rpc,ready.is_set)
        port=rpc.add_insecure_port("127.0.0.1:0");rpc.start()
        try:
            self.assertFalse(check_ready(f"127.0.0.1:{port}",1))
            ready.set();self.assertTrue(check_ready(f"127.0.0.1:{port}",1))
            ready.clear();self.assertFalse(check_ready(f"127.0.0.1:{port}",1))
        finally:rpc.stop(0).wait()

    def test_monitor_rewarms_after_model_disappears(self):
        ready=threading.Event();stopping=Mock();stopping.is_set.return_value=False;stopping.wait.side_effect=[False,True]
        with patch.object(server,"warm_model",return_value=True) as warm,patch.object(server,"is_model_loaded",return_value=False):
            server.maintain_model(stopping,ready)
        self.assertEqual(warm.call_count,2);self.assertTrue(ready.is_set())

    def test_unready_model_is_fast_emergency_response_not_a_model_call(self):
        provider=Mock()
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True,ready=lambda:False).Help(request(),Context())
        provider.assert_not_called()
        self.assertEqual(reply.fallback_reason,help_pb2.FALLBACK_REASON_MODEL_UNAVAILABLE)
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_TEMPLATE)

    def test_residency_checks_exact_model_identity(self):
        response=MagicMock();response.__enter__.return_value.read.return_value=b'{"models":[{"name":"another:7b"}]}'
        with patch.object(server,"LLM_MODEL","qwen2.5:7b"),patch.object(server,"urlopen",return_value=response):
            self.assertFalse(server.is_model_loaded())
        response.__enter__.return_value.read.return_value=b'{"models":[{"name":"qwen2.5:7b"}]}'
        with patch.object(server,"LLM_MODEL","qwen2.5:7b"),patch.object(server,"urlopen",return_value=response):
            self.assertTrue(server.is_model_loaded())
