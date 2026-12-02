import json
from pathlib import Path
import unittest

from operator_contracts import ContractError, Protocol


class InjectionSurfacesTest(unittest.TestCase):
    def test_shared_context_surfaces(self):
        root = Path(__file__).resolve().parents[3] / "schemas"
        protocol = Protocol(root)
        for case in json.loads((root / "fixtures/context-injection-surfaces.json").read_text()):
            with self.subTest(case=case["name"]):
                context = json.loads((root / "fixtures/engine-context-example.json").read_text())
                context["model"]["tool_selection"] = {"injection_surfaces": case["surfaces"]}
                raw = json.dumps(context).encode()
                if case["valid"]:
                    protocol.validate_engine_context(raw)
                else:
                    with self.assertRaises(ContractError):
                        protocol.validate_engine_context(raw)
