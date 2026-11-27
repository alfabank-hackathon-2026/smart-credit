import json
from pathlib import Path
import unittest
from help.composition import validate_text
from help.validation import PlanError

class ProseValidationTests(unittest.TestCase):
    def test_shared_product_grounding_examples(self):
        path=Path(__file__).resolve().parents[3]/"pkg/assistanthelp/testdata/prose-validation.json"
        for case in json.loads(path.read_text()):
            with self.subTest(case=case["id"]):
                try:
                    validate_text(case["text"],case["source"],1300)
                    accepted=True
                except PlanError:
                    accepted=False
                self.assertEqual(accepted,case["allowed"])
