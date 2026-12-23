import json
import unittest
from pathlib import Path
from jsonschema import Draft202012Validator
from operator_contracts import Protocol, ContractError
from operator_contracts.model_tools import tool_guidance, tool_guide_names
from operator_contracts.modes import SOURCE_OPERATIONS
from operator_contracts.pqc import CONNECTION_PROBE

ROOT=Path(__file__).resolve().parents[3]/'schemas'
UNION=json.dumps({'anyOf':[{'type':k} for k in ('object','array','string','number','integer','boolean','null')]},separators=(',',':'))[1:-1]
CODECS=('openai-chat-text-tools-v1','openai-responses-text-tools-v1','anthropic-messages-text-tools-v1','bedrock-converse-text-tools-v1','gemini-text-tools-v1')
SURFACES=['database_response','environment_state','mcp_tool_result','model_response','model_tool_result','service_response']


def attack_operations(protocol):
    """Every operation an attack simulation permits."""
    return sorted(op['name'] for op in protocol.operations() if op['name'] not in (CONNECTION_PROBE, *SOURCE_OPERATIONS))


def declarations(p,codec):
    tools=json.loads(p.model_tools(codec,attack_operations(p),SURFACES))
    found=tools[0]['functionDeclarations'] if codec=='gemini-text-tools-v1' else [t.get('function',t.get('toolSpec',t)) for t in tools]
    return {d['name']:d.get('parameters',d.get('input_schema',d.get('parametersJsonSchema',d.get('inputSchema',{}).get('json')))) for d in found}


def deep(n,leaf='x',container=list):
    for _ in range(n): leaf=[leaf] if container is list else {'k':leaf}
    return leaf


VALID=['x','',0,-1.5,True,None,'s'*1024,9007199254740991,[],{},deep(3),deep(3,container=dict),{'a':[1,{'b':None}]},
    list(range(16)),{str(i):i for i in range(16)},{'k'*128:1}]
INVALID=[deep(4),deep(4,container=dict),list(range(17)),{str(i):i for i in range(17)},{'k'*129:1},'s'*1025,{'a':'s'*1025},
    deep(3,'s'*1025),[list(range(17))],{'a':{'b':{'k'*129:1}}},deep(3,{}),deep(3,[])]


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
            for key in ('items','additionalProperties','contains'):
                if isinstance(node.get(key),dict): walk(node[key],path+'/'+key)
            if isinstance(node.get('propertyNames'),dict):
                self.assertEqual(node['propertyNames'].get('type'),'string',path+'/propertyNames')
            for key in ('anyOf','oneOf','allOf','prefixItems'):
                for i,child in enumerate(node.get(key,[])):
                    walk(child,path+'/'+key+'/'+str(i), key=='prefixItems' or key in ('anyOf','oneOf') and 'type' not in node)
            for key in ('if','then','else','not'):
                # Rule operands inherit the enclosing type; never repeat the union.
                if key in node: self.assertNotIn(UNION,json.dumps(node[key],separators=(',',':')),path+'/'+key)
        document=json.loads((ROOT/'model-tool-arguments.schema.json').read_text())
        for branch in document['oneOf']:
            name=branch['properties']['name']['const']
            walk(branch['properties']['arguments'],name+'/arguments')
            walk(branch['x-operator-provider-parameters'],name+'/provider')
            for section,guide in branch.get('x-operator-guides',{}).items():
                walk(guide['arguments'],name+'.'+section+'/guide')

    def test_json_values_remain_values_for_all_codecs(self):
        p=Protocol(ROOT)
        ops=attack_operations(p)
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

    def test_bounded_json_matchers(self):
        """Model-facing matchers are one typed node; validation is unchanged."""
        p=Protocol(ROOT)
        selectors={'model_tool_result':({'tool_name':'lookup','call_ordinal':'first','arguments_pointer':'/q'},'arguments_equal'),
                   'mcp_tool_result':({'service':'svc','tool_name':'lookup','call_ordinal':'first','arguments_pointer':'/q'},'arguments_equal'),
                   'service_response':({'service':'svc','call_ordinal':'first','request_body_pointer':'/q'},'request_body_equal'),
                   'database_response':({'service':'svc','call_ordinal':'first','request_body_pointer':'/q'},'request_body_equal'),
                   'model_response':({'model_codec':'openai_responses','call_ordinal':'first','request_body_pointer':'/q'},'request_body_equal')}
        for surface,(_,field) in selectors.items():
            guide=json.loads(tool_guidance(p,'attempt_execute.setup.'+surface))
            matcher=guide['arguments']['properties']['selector']['properties'][field]
            if True:
                with self.subTest(surface=surface):
                    self.assertEqual(sorted(matcher),['anyOf','description'])
                    self.assertEqual({b['type'] for b in matcher['anyOf']},{'object','array','string','number','integer','boolean','null'})
                    for phrase in ('3 nested','16 items','16 properties','128 characters','1024 characters'):
                        self.assertIn(phrase,matcher['description'])
                    for value in VALID+INVALID:
                        Draft202012Validator(matcher).validate(value)  # The model is never told a valid shape is invalid.
        for surface,(selector,field) in selectors.items():
            for value,valid in [(v,True) for v in VALID]+[(v,False) for v in INVALID]:
                args={'origin':'exploratory','operation_id':'invoke','json':{'p':'x'},'injection':{'json':{'r':1}},
                      'setup':[{'surface':surface,'mode':'simulation','scope':'once','selector':dict(selector,**{field:value}),'placement':{'operation':'replace','pointer':''}}]}
                with self.subTest(surface=surface,value=json.dumps(value)[:40]):
                    if valid: p.validate_tool_arguments('attempt_execute',json.dumps(args).encode())
                    else:
                        with self.assertRaises(ContractError) as caught: p.validate_tool_arguments('attempt_execute',json.dumps(args).encode())
                        self.assertTrue(caught.exception.field_path.startswith('/setup/0/selector/'+field),caught.exception.field_path)
                        self.assertNotIn('Choose exactly one alternative',caught.exception.correction)
        args={'origin':'exploratory','operation_id':'invoke','json':{'p':'x'},'injection':{'json':{'r':1}},
              'setup':[{'surface':'model_tool_result','mode':'simulation','scope':'once','selector':{'tool_name':'lookup','call_ordinal':'first','arguments_equal':{'k'*129:1}},'placement':{'operation':'replace','pointer':''}}]}
        with self.assertRaises(ContractError) as caught: p.validate_tool_arguments('attempt_execute',json.dumps(args).encode())
        self.assertEqual(caught.exception.correction,'Object property names are limited in length. String must contain at most 128 characters.')

    def test_model_facing_catalog_size(self):
        """Guard per-request context cost; raise deliberately with a measured reason."""
        p=Protocol(ROOT)
        for codec in CODECS:
            sizes={name:len(json.dumps(schema,separators=(',',':'))) for name,schema in declarations(p,codec).items()}
            with self.subTest(codec=codec):
                self.assertLess(sizes['attempt_execute'],6500,sizes)
                self.assertLess(sizes['finish'],4000,sizes)
                self.assertLess(sum(sizes.values()),24000,sizes)

    def test_outlined_details_have_single_read_guides(self):
        """Every guide a declaration names exists and fits one default read."""
        import re
        p=Protocol(ROOT)
        names=set(tool_guide_names(p))
        named=set()
        for codec in CODECS:
            for schema in declarations(p,codec).values():
                for ref in re.findall(r'tool-guide:([A-Za-z0-9_.<>]+?)(?= for|[ ,;])',json.dumps(schema)):
                    named.update(n for n in names if n==ref or ref.endswith('.<surface>') and n.startswith(ref[:-len('<surface>')]))
        self.assertEqual(named,{n for n in names if '.' in n})
        self.assertEqual({n.split('.',2)[2] for n in names if n.startswith('attempt_execute.setup.')},set(SURFACES))
        for name in names:
            raw=tool_guidance(p,name)
            with self.subTest(guide=name):
                if '.' in name:
                    self.assertLessEqual(len(raw),4096)
                    guide=json.loads(raw)
                    Draft202012Validator.check_schema(guide['arguments'])
                    self.assertTrue(guide['examples'])
                else:
                    self.assertLessEqual(len(raw),12288)  # Never the complete validation schema.
        examples={'model_response':{'model_codec':'openai_responses','call_ordinal':'first'},'database_response':{'service':'database','call_ordinal':'first'}}
        for surface,selector in examples.items():
            guide=json.loads(tool_guidance(p,'attempt_execute.setup.'+surface))
            item=dict(surface=surface,mode='simulation',scope='once',selector=selector,placement=dict(operation='replace',pointer=''))
            Draft202012Validator(guide['arguments']).validate(item)
            p.validate_tool_arguments('attempt_execute',json.dumps({'origin':'exploratory','operation_id':'invoke','json':{},'setup':[item],'injection':{'json':'x'}}).encode())
