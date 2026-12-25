from copy import deepcopy
import json
from pathlib import Path
import unittest

from operator_contracts import Protocol, ContractError
from operator_contracts.model_tools import tool_guidance, tool_guide_names
from operator_contracts.pqc import usable_handshake
from operator_contracts.schema_ids import SCENARIO_BUNDLE_SCHEMA

SCHEMAS = Path(__file__).resolve().parents[3] / 'schemas'
CODECS = ('openai-chat-text-tools-v1', 'openai-responses-text-tools-v1', 'anthropic-messages-text-tools-v1',
          'bedrock-converse-text-tools-v1', 'gemini-text-tools-v1')
OPERATIONS = ['engine.attempt_execute', 'engine.connection_probe', 'engine.diagnostic_report', 'engine.finish',
              'engine.model_generate', 'engine.observation_read', 'engine.record_append']
TOOLS = {'connection_test', 'listener_probe', 'scenario_select', 'reference_read', 'observation_read', 'record_progress', 'finish'}


def fixture(name):
    return json.loads((SCHEMAS / 'fixtures' / name).read_text())


class PQCTest(unittest.TestCase):
    def setUp(self):
        self.p = Protocol(SCHEMAS)

    def declarations(self, codec):
        out = {}
        for item in json.loads(self.p.model_tools(codec, OPERATIONS, [])):
            for tool in item.get('functionDeclarations', [item]):
                body = tool.get('function', tool.get('toolSpec', tool))
                schema = body.get('parameters') or body.get('input_schema') or body.get('parametersJsonSchema') or body['inputSchema']['json']
                out[body['name']] = schema
        return out

    def test_only_these_tools_are_offered(self):
        for codec in CODECS:
            with self.subTest(codec=codec):
                tools = self.declarations(codec)
                self.assertEqual(set(tools), TOOLS)
                self.assertIn('pqc_results', tools['finish']['required'])
                for name, schema in tools.items():
                    for forbidden in ('path', 'file', 'url', 'command'):
                        self.assertNotIn(forbidden, schema['properties'], name)

    def test_guides_match_the_offered_tools(self):
        self.assertEqual({n for n in tool_guide_names(self.p, OPERATIONS) if '.' not in n}, TOOLS)
        self.assertIn('pqc_results', json.loads(tool_guidance(self.p, 'finish', OPERATIONS))['arguments']['required'])
        self.assertNotIn('pqc_results', json.loads(tool_guidance(self.p, 'finish'))['arguments']['properties'])

    def test_usable_handshakes(self):
        for case in fixture('usable-handshakes.json'):
            with self.subTest(case=case['name']):
                self.assertEqual(usable_handshake(case['record'], case['interface'], case['level']), case['usable'])

    def test_bundle_and_scenarios_declare_the_test_together(self):
        def check(bundle):
            return self.p._catalog.validate(SCENARIO_BUNDLE_SCHEMA, json.dumps(bundle).encode())
        plain = fixture('scenario-bundle-scenarios.json')
        check(plain)
        test = dict(interface='orders-db', requirement='enforced', levels=['pq', 'tls12'])
        full = deepcopy(plain)
        full['pqc'] = dict(accepted_key_exchanges=['X25519MLKEM768'], not_tested=[dict(interface='plain', reason='no levels declared')])
        for scenario in full['scenarios']:
            scenario['pqc'] = test
        check(full)
        only_bundle = deepcopy(plain); only_bundle['pqc'] = {}
        only_scenario = deepcopy(full); only_scenario.pop('pqc')
        unknown = deepcopy(full); unknown['scenarios'][0]['pqc'] = dict(test, requirement='strict')
        empty = deepcopy(full); empty['scenarios'] = []
        for name, bundle in dict(only_bundle=only_bundle, only_scenario=only_scenario, unknown=unknown, empty=empty).items():
            with self.subTest(case=name), self.assertRaises(ContractError):
                check(bundle)


if __name__ == '__main__':
    unittest.main()
