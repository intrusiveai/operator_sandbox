import json
import unittest
from pathlib import Path
from jsonschema import Draft202012Validator
from operator_contracts import Protocol

ROOT=Path(__file__).resolve().parents[3]/'schemas'


class TypedJSONTools(unittest.TestCase):
    def test_all_value_positions_are_explicit(self):
        def walk(node, path, value=True):
            if isinstance(node,bool):
                self.assertFalse(node, path)  # false admits no value; true is untyped.
                return
            if value:
                self.assertTrue(set(node)&{'type','enum','const','anyOf','oneOf'}, path)
            for group in ('properties','patternProperties'):
                for key,child in node.get(group,{}).items(): walk(child,path+'/'+group+'/'+key)
            for key in ('items','additionalProperties','propertyNames','contains'):
                if isinstance(node.get(key),dict): walk(node[key],path+'/'+key)
            for key in ('anyOf','oneOf','allOf','prefixItems'):
                for i,child in enumerate(node.get(key,[])):
                    walk(child,path+'/'+key+'/'+str(i), key=='prefixItems' or key in ('anyOf','oneOf') and 'type' not in node)
            for key in ('if','then','else','not'):
                if key in node: walk(node[key],path+'/'+key,False)
        document=json.loads((ROOT/'model-tool-arguments.schema.json').read_text())
        for branch in document['oneOf']:
            name=branch['properties']['name']['const']
            walk(branch['properties']['arguments'],name+'/arguments')
            walk(branch['x-operator-provider-parameters'],name+'/provider')

    def test_json_values_remain_values_for_all_codecs(self):
        p=Protocol(ROOT)
        ops=sorted(op['name'] for op in p.operations())
        for codec in ('openai-chat-text-tools-v1','openai-responses-text-tools-v1','anthropic-messages-text-tools-v1','bedrock-converse-text-tools-v1','gemini-text-tools-v1'):
            tools=json.loads(p.model_tools(codec,ops,['model_response']))
            declarations=tools[0]['functionDeclarations'] if codec=='gemini-text-tools-v1' else [t.get('function',t.get('toolSpec',t)) for t in tools]
            for declaration in declarations:
                schema=declaration.get('parameters',declaration.get('input_schema',declaration.get('parametersJsonSchema',declaration.get('inputSchema',{}).get('json'))))
                if declaration['name'] not in ('attempt_execute','artifact_publish'): continue
                values=[schema['properties']['json']]
                if declaration['name']=='attempt_execute': values.append(schema['properties']['injection']['properties']['json'])
                for value_schema in values:
                    types=[branch['type'] for branch in value_schema['anyOf']]
                    self.assertEqual(set(types),{'object','array','string','number','integer','boolean','null'})
                    for value in ({'message':'hi'},[1],None,True,3,1.5,'123','true','{"message":"hi"}'):
                        Draft202012Validator(value_schema).validate(value)
            for value in ({'message':'hi'},[],None,False,3,1.5,'123','true','{"message":"hi"}'):
                args=dict(origin='exploratory',operation_id='invoke',json=value)
                normalized=p.normalize_tool_arguments('attempt_execute',json.dumps(args).encode(),dict(campaign_id='c',call_id='q',resources={}))
                self.assertEqual(normalized['arguments']['input']['value'],value)
