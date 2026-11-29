"""Offline checks for the ordinary documentary authority seed (no live API)."""
import base64
import json
import re
import unittest

from scripts.seed_agent_representations import ROOT, authority_pdf, seed


class AgentRepresentationSeedTest(unittest.TestCase):
    def test_all_profiles_register_authority_without_credit_commands(self):
        calls = []
        seed(lambda *args: calls.append(args), "analyst-token")
        companies = json.loads((ROOT / "pkg/demodata/companies.json").read_text())
        self.assertEqual(len(calls), len(companies))
        ids = set()
        for (method, path, token, body), company in zip(calls, companies):
            self.assertEqual((method, path, token),
                             ("POST", "/backoffice/agent-representations", "analyst-token"))
            self.assertEqual(body["company"]["inn"], company["inn"])
            self.assertNotIn(body["id"], ids)
            ids.add(body["id"])
            self.assertIn("form.amount", body["allowed_items"])
            self.assertIn("form.credit_request", body["allowed_items"])
            self.assertEqual(base64.b64decode(body["evidence_pdf"]), authority_pdf(company["inn"]))
        replay = []
        seed(lambda *args: replay.append(args), "analyst-token")
        self.assertEqual(calls, replay)

    def test_authority_text_is_inside_the_pdf_page(self):
        pdf = authority_pdf("7707083893")
        width, height = map(int, re.search(rb"/MediaBox \[0 0 (\d+) (\d+)\]", pdf).groups())
        x, y = map(int, re.search(rb" Tf (\d+) (\d+) Td", pdf).groups())
        self.assertGreater(x, 0)
        self.assertLess(x, width)
        self.assertGreater(y, 0)
        self.assertLess(y, height)
        self.assertIn(b"client signs loan", pdf)


if __name__ == "__main__":
    unittest.main()
