import sys
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import json
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from urllib.request import Request
from help.transport import read_ollama_stream
from help.observability import measure_request


class Handler(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(200);self.send_header("Content-Type","application/x-ndjson");self.end_headers()
        try:
            if self.path=="/stall":time.sleep(.2)
            chunk={"response":"{\"i\":1}","done":False}
            if self.path=="/chat":chunk={"message":{"content":"{\"i\":1}","thinking":"private internal thought"},"done":False}
            self.wfile.write(json.dumps(chunk).encode()+b"\n");self.wfile.flush()
            if self.path=="/truncated":return
            self.wfile.write(json.dumps({"response":"","done":True,"model":"synthetic","eval_duration":1000000}).encode()+b"\n");self.wfile.flush()
        except (BrokenPipeError,ConnectionResetError): pass


class TransportTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.http=ThreadingHTTPServer(("127.0.0.1",0),Handler)
        cls.worker=threading.Thread(target=lambda:cls.http.serve_forever(poll_interval=.01),daemon=True);cls.worker.start()
    @classmethod
    def tearDownClass(cls):
        cls.http.shutdown();cls.http.server_close();cls.worker.join(timeout=1)
    def request(self,path):return Request(f"http://127.0.0.1:{self.http.server_port}{path}",data=b"{}",headers={"Content-Type":"application/json"})
    def test_complete_stream_is_assembled_and_internal_first_token_is_measured(self):
        with measure_request("client","QUESTION") as measured:
            result=read_ollama_stream(self.request("/ok"),1)
        self.assertEqual(json.loads(result["response"]),{"i":1})
        self.assertEqual(result["model"],"synthetic")
        self.assertIn("model_first_token",measured)
    def test_chat_content_is_assembled_without_exposing_thinking(self):
        result=read_ollama_stream(self.request("/chat"),1)
        self.assertEqual(json.loads(result["response"]),{"i":1})
        self.assertNotIn("private",result["response"])

    def test_incomplete_stream_never_returns_a_partial_answer(self):
        with self.assertRaises(ValueError):read_ollama_stream(self.request("/truncated"),1)
    def test_wall_deadline_limits_stalled_stream(self):
        start=time.monotonic()
        with self.assertRaises(TimeoutError):read_ollama_stream(self.request("/stall"),.03)
        self.assertLess(time.monotonic()-start,.15)
