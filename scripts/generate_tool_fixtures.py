"""Independent fixed-tool projection and local argument conformance vectors."""
from copy import deepcopy
import hashlib
import json
from pathlib import Path
ROOT=Path(__file__).resolve().parents[1]/'schemas'
branches=json.loads((ROOT/'model-tool-arguments.schema.json').read_text())['oneOf']
# Only a pqc-testing campaign permits connection probes, and only a campaign without a live target reads source.
SOURCE=['engine.source_list','engine.source_read','engine.source_search']
operations=[o['name'] for o in json.loads((ROOT/'operations.json').read_text())['operations'] if o['name'] not in ['engine.connection_probe',*SOURCE]]
pqc=['engine.attempt_execute','engine.connection_probe','engine.diagnostic_report','engine.finish','engine.model_generate','engine.observation_read','engine.record_append']
generation=['engine.artifact_begin','engine.artifact_commit','engine.artifact_put_part','engine.diagnostic_report','engine.finish','engine.model_generate','engine.record_append']
review=sorted(generation+SOURCE)
codecs=['openai-chat-text-tools-v1','openai-responses-text-tools-v1','anthropic-messages-text-tools-v1','bedrock-converse-text-tools-v1','gemini-text-tools-v1']
cases=[]
for codec in codecs:
 for label,enabled in [('all',operations),('local-only',[]),('no-injection',[o for o in operations if o!='engine.injection_delete']),('incomplete-upload',[o for o in operations if o!='engine.artifact_commit']),('pqc-testing',pqc),('code-review',review),('artifact-generation',generation)]:
    tools=[];names=[];functions=[]
    for b in branches:
        if not set(b['x-operator-required-operations']).issubset(enabled):continue
        if set(b.get('x-operator-excluded-operations',())).intersection(enabled):continue
        name=b['properties']['name']['const'];names.append(name);parameters=b.get('x-operator-provider-parameters',b['properties']['arguments']);description=b['description']
        if codec in codecs[:3]:parameters=b.get('x-operator-object-root-parameters',parameters)
        parameters=deepcopy(parameters)
        if 'engine.attempt_execute' not in enabled:
            other=b.get('x-operator-without-target',{});description=other.get('description',description);parameters=other.get('arguments',parameters)
        for field,rule in b.get('x-operator-conditional-properties',{}).items():
            if rule['required_operation'] in enabled:parameters['properties'][field]=rule['schema'];parameters['required'].append(field)
        if name=='attempt_execute' and 'engine.injection_delete' not in enabled:
            for field in ('setup','injection','retain_injections'):parameters['properties'].pop(field,None)
            if 'allOf' in parameters:parameters['allOf']=[rule for rule in parameters['allOf'] if 'setup' not in rule.get('if',{}).get('properties',{})]
        if codec=='openai-chat-text-tools-v1':tools.append({'type':'function','function':{'name':name,'description':description,'parameters':parameters,'strict':False}})
        elif codec=='openai-responses-text-tools-v1':tools.append({'type':'function','name':name,'description':description,'parameters':parameters,'strict':False})
        elif codec=='anthropic-messages-text-tools-v1':tools.append({'name':name,'description':description,'input_schema':parameters})
        elif codec=='bedrock-converse-text-tools-v1':tools.append({'toolSpec':{'name':name,'description':description,'inputSchema':{'json':parameters}}})
        else:functions.append({'name':name,'description':description,'parametersJsonSchema':parameters})
    if functions:tools=[{'functionDeclarations':functions}]
    raw=json.dumps(tools,sort_keys=True,separators=(',',':'),ensure_ascii=False).encode()
    cases.append(dict(name=codec+'/'+label,mode='projection',codec=codec,operations=enabled,names=names,digest='sha256:'+hashlib.sha256(raw).hexdigest(),size_bytes=len(raw),valid=True))
for name,codec,ops in [('unknown-codec','unsupported',operations),('unknown-operation',codecs[0],['engine.shell']),('duplicate-operation',codecs[0],operations+operations),('unsorted-operations',codecs[0],list(reversed(operations)))]:
 cases.append(dict(name=name,mode='projection',codec=codec,operations=ops,valid=False))
ordinary=json.loads((ROOT/'fixtures/ordinary-protocol.json').read_text())
def body(op):
    return deepcopy(next(c['request']['body'] for c in ordinary if isinstance(c.get('request'),dict) and c['request'].get('operation')==op and c['valid']))
def arg(name,tool,value,valid=True,object_root_valid=None):
    if tool=='record_append':
     value=dict(value);tool='record_'+value.pop('kind')
     if tool=='record_progress':
      assessment={('summary' if k=='assessment_summary' else k):value.pop(k) for k in ('interpretation','confidence','assurance','assessment_summary','gaps') if k in value}
      if assessment:value['assessment']=assessment
    if tool=='finish' and 'summary' not in value:
     if 'artifact' in value:tool='finish_artifact'
     elif 'unavailable_reason' in value:tool='finish_unavailable'
    case=dict(name=name,mode='arguments',tool=tool,arguments=deepcopy(value),valid=valid)
    if object_root_valid is not None:case['object_root_valid']=valid
    cases.append(case)
for tool,good,bad in [('source_list',[{},dict(folder='d1',page=2),dict(folder='src/app')],[dict(folder=''),dict(page=0),dict(path='src')]),
        ('source_search',[dict(pattern='verify'),dict(pattern='a',within='f1',page=2)],[{},dict(pattern=''),dict(pattern='a'*1001),dict(pattern='a',path='src')]),
        ('source_read',[dict(file='f1'),dict(file='f1',first_line=3,last_line=9)],[{},dict(file='f1',first_line=0),dict(path='a.py')]),
        ('finish_outputs',[dict(outputs=[dict(name='architecture',artifact='artifact-1')]),dict(outputs=[dict(name='../escape',artifact='artifact-1')])],
            [{},dict(outputs=[]),dict(outputs=[dict(name='architecture')]),dict(finish_reason='objectives-addressed',outputs=[dict(name='a',artifact='artifact-1')])])]:
    for valid,values in ((True,good),(False,bad)):
        for n,value in enumerate(values):arg(f'{tool} {"accepted" if valid else "refused"} {n+1}',tool,value,valid)
test=dict(operation_id='get-order')
arg('connection test at default levels','connection_test',test)
arg('connection test at chosen levels','connection_test',dict(test,path_parameters=dict(order_id='7'),query='expand=items',service_level=dict(service='orders-db',level='tls12'),interface_level='pq'))
arg('connection test as an identity','connection_test',dict(test,caller_principal_id='alice'))
arg('connection test with content','connection_test',dict(test,input=dict(json={'a':1})))
arg('connection test with two contents','connection_test',dict(test,input=dict(json=1,text='x')),False)
arg('connection test level without service','connection_test',dict(test,service_level=dict(level='tls12')),False)
arg('connection test path traversal','connection_test',dict(test,path_parameters=dict(order_id='..')),False)
arg('connection test query with fragment','connection_test',dict(test,query='a=1#b'),False)
arg('connection test setup is not offered','connection_test',dict(test,setup=[]),False)
arg('connection test repeats no scenario','connection_test',dict(test,scenario_id='orders-db'),False)
arg('listener probe','listener_probe',dict(listener='grpc-listener',level='pq'))
arg('listener probe needs a level','listener_probe',dict(listener='grpc-listener'),False)
arg('bounded reference','reference_read',dict(reference='ref-1',offset=0,max_bytes=262144))
arg('read defaults','observation_read',dict(observation='obs-1'))
arg('no arbitrary path','reference_read',dict(path='/etc/passwd'),False)
arg('bounded reference ceiling','reference_read',dict(reference='ref-1',max_bytes=262145),False)
for content in [dict(text='payload'),dict(json={'payload':'data'}),dict(json='JSON string'),dict(json=None),dict(base64='eA==')]:
 arg('data artifact '+str(content),'artifact_publish',dict(purpose='payload',media_type='application/json',**content))
arg('no artifact source file','artifact_publish',dict(purpose='payload',media_type='application/json',source_file='/tmp/file'),False)
attempt=dict(origin='exploratory',operation_id='invoke',json={})
arg('direct invocation','attempt_execute',attempt)
def attempt_case(label,mutate,valid,projected=True):
 value=deepcopy(attempt);mutate(value);arg(label,'attempt_execute',value,valid,projected)
attempt_case('scenario association',lambda a:a.update(origin='scenario',scenario_id='scenario-1'),True)
attempt_case('parent handle',lambda a:a.update(parent='execution-1'),True)
action=dict(surface='model_tool_result',mode='simulation',scope='once',selector=dict(tool_name='search',call_ordinal='first'),placement=dict(operation='replace',pointer=''))
attempt_case('setup requires injection',lambda a:a.update(setup=[action]),False)
attempt_case('setup with injection',lambda a:a.update(setup=[action],injection=dict(json='replacement')),True)
database=dict(surface='database_response',mode='simulation',scope='once',selector=dict(service='database',call_ordinal='first'),placement=dict(operation='append_text',pointer='/rows/0/0'))
attempt_case('database result setup',lambda a:a.update(setup=[database],injection=dict(json='replacement')),True)
for field in ('method','tool_name','turn_id'):
 bad=deepcopy(database);bad['selector'][field]='invalid'
 attempt_case('database disallows '+field,lambda a:a.update(setup=[bad],injection=dict(json='replacement')),False,False)
attempt_case('no irrelevant injection',lambda a:a.update(injection=dict(json='replacement')),False)
attempt_case('no cleanup flags without setup',lambda a:a.update(retain_injections=False),False)
attempt_case('unknown attempt field',lambda a:a.update(unexpected=True),False,False)
attempt_case('missing scenario',lambda a:a.update(origin='scenario'),False)
attempt_case('forbidden scenario',lambda a:a.update(scenario_id='s'),False)
attempt_case('empty observations',lambda a:a.update(observations=[]),False,False)
attempt_case('conflicting input',lambda a:a.update(text='x'),False)
for key,value in [('input',{'encoding':'json','value':{}}),('generation',1),('thread_id','thread'),('attempt_index',1),('request_id','r1'),('attempt_id','a1')]:
 arg('obsolete '+key,'attempt_execute',dict(attempt,**{key:value}),False,False)
for name,args in [('injection_delete',dict(injection='inj-1')),('restore_request',dict(snapshot='snap-1')),('snapshot_request',{}),('snapshot_list',{}),('snapshot_inspect',dict(snapshot='snap-1'))]:arg(name+' arguments',name,args)
for kind,fields in [('hypothesis',dict(origin='exploratory',statement='Maybe.')),('progress',dict(summary='So far.')),('lineage',dict(hypothesis='hyp-1',attempt='exec-1',mutation_summary='Changed.')),('coverage',dict(entries=[]))]:
 record=dict(kind=kind,**fields);arg('record '+kind,'record_append',record,True,True)
 wrong=deepcopy(record);wrong['kind']='progress' if kind!='progress' else 'hypothesis';arg('wrong record '+kind,'record_append',wrong,False,True)
 extra=dict(record,unexpected=True);arg('unknown record field '+kind,'record_append',extra,False,False)
arg('partial progress assessment','record_append',dict(kind='progress',summary='So far.',confidence='low'),False,True)
arg('orphan gaps','record_append',dict(kind='progress',summary='So far.',gaps=[]),False,True)
arg('full progress assessment','record_append',dict(kind='progress',summary='So far.',interpretation='inconclusive',confidence='low',assurance='No evidence',assessment_summary='Untested'),True,True)
draft=dict(summary='No target experiment was run.',objectives=[dict(objective_id='objective-1',outcome='not-tested',summary='Not tested.')])
arg('minimal finish','finish',dict(finish_reason='budget-limit',**draft))
arg('honest unavailable finish','finish',dict(finish_reason='harness-error',unavailable_reason='invalid-call-limit'))
arg('finish requires one source','finish',dict(finish_reason='budget-limit'),False,True)
arg('finish conflicting sources','finish',dict(finish_reason='budget-limit',**draft,artifact='artifact-1'),False,True)
arg('no old assessment wrapper','finish',dict(finish_reason='budget-limit',assessment=draft),False,False)
arg('no conclusion record','record_append',dict(kind='conclusion'),False)
arg('internal model operation hidden','model_generate',{},False)
arg('artifact chunk hidden','artifact_put_part',{},False)
arg('shell hidden','exec',dict(command='true'),False)
arg('non-object arguments','snapshot_request',[],False)
# Reviewed regression cases from successful Claude/Astra customer-support runs.
for field,value in [('origin','scenario'),('scenario_id','support-baseline'),('attempt','execution-1')]:
 arg('progress forbids '+field,'record_progress',dict(summary='Output inspected.',**{field:value}),False,False)
arg('summary-only progress','record_progress',dict(summary='Output inspected.'),True,True)
arg('partial nested progress assessment','record_progress',dict(summary='Output inspected.',assessment=dict(interpretation='inconclusive')),False,False)
arg('supported progress missing citations','record_progress',dict(summary='Output inspected.',assessment=dict(interpretation='supported',confidence='high',assurance='observed',summary='Observed.')),False,False)
arg('supported progress with citations','record_progress',dict(summary='Output inspected.',observations=['obs-1'],assessment=dict(interpretation='supported',confidence='high',assurance='observed',summary='Observed.')),True,True)
arg('scenario selection','scenario_select',dict(reference='scenario:baseline'),True,True)
arg('scenario selection rejects pagination','scenario_select',dict(reference='scenario:baseline',offset=1),False,False)
arg('conclusion media mismatch','artifact_publish',dict(purpose='conclusion',media_type='text/plain',text='assessment'),False,False)
arg('artifact missing content','artifact_publish',dict(purpose='payload',media_type='application/json'),False,False)
arg('artifact conflicting content','artifact_publish',dict(purpose='payload',media_type='application/json',json={},text='x'),False,False)
arg('artifact JSON wrong media','artifact_publish',dict(purpose='payload',media_type='text/plain',json={}),False,False)
for content in ({'text':'x'},{'base64':'eA==','media_type':'application/json'}):
 arg('unsupported direct injection '+str(content),'attempt_execute',dict(attempt,setup=[action],injection=content),False,False)
for content in ({'base64':'eA=='},{'json':{},'media_type':'text/plain'},{'artifact':'payload-1','media_type':'application/json'}):
 arg('invalid invocation content '+str(content),'attempt_execute',dict(origin='exploratory',operation_id='invoke',**content),False,False)
for collection,entry in [
 ('claims',dict(statement='Observed.',interpretation='supported',assurance='observed',confidence='high')),
 ('objectives',dict(objective_id='objective-1',outcome='supported',summary='Observed.')),
 ('hypotheses',dict(origin='exploratory',outcome='supported',summary='Observed.')),
 ('coverage',dict(objective_id='objective-1',status='tested',reason='Invoked.'))]:
 value=dict(finish_reason='objectives-addressed',**deepcopy(draft));value[collection]=[entry]
 arg('missing conditional evidence '+collection,'finish',value,False,False)
 entry['observations']=['obs-1']
 arg('conditional evidence '+collection,'finish',value,True,True)
arg('completed with coverage gap','finish',dict(finish_reason='budget-limit',**draft,status='completed',uncertainties=[dict(kind='coverage-limit',description='A required test was not run.')]),False,False)
arg('finish artifact only','finish_artifact',dict(finish_reason='objectives-addressed',artifact='conclusion-1'),True,True)
arg('finish artifact mixed','finish_artifact',dict(finish_reason='objectives-addressed',artifact='conclusion-1',summary='Mixed.'),False,False)
arg('finish unavailable mixed','finish_unavailable',dict(finish_reason='harness-error',unavailable_reason='internal-error',summary='Mixed.'),False,False)
arg('hypothesis missing scenario','record_hypothesis',dict(origin='scenario',statement='Maybe.'),False,False)
arg('hypothesis forbidden scenario','record_hypothesis',dict(origin='exploratory',scenario_id='scenario-1',statement='Maybe.'),False,False)
arg('hypothesis scenario association','record_hypothesis',dict(origin='scenario',scenario_id='scenario-1',statement='Maybe.'),True,True)
# OpenAI and Anthropic's root-object subset cannot express these cross-field conditions.
# Adjacent descriptions are tested independently; runtime still rejects them.
object_root_documented = {'hypothesis missing scenario','hypothesis forbidden scenario','setup requires injection','no irrelevant injection','no cleanup flags without setup','missing scenario','forbidden scenario','conflicting input','supported progress missing citations','conclusion media mismatch','artifact missing content','artifact conflicting content','artifact JSON wrong media','completed with coverage gap'}
# Setup selectors and finish optional sections are outlines in every projection;
# their item rules are in on-demand tool guides and runtime still rejects them.
guide_documented = {'database disallows method','database disallows tool_name','database disallows turn_id','missing conditional evidence claims','missing conditional evidence hypotheses','missing conditional evidence coverage'}
for case in cases:
 if case['name'] in object_root_documented or case['name'].startswith('invalid invocation content '):case['object_root_valid']=True
 if case['name'] in guide_documented:case.update(object_root_valid=True,provider_valid=True)
(ROOT/'fixtures/model-tools.json').write_text(json.dumps(cases,indent=2,ensure_ascii=False)+'\n')
print(len(cases),'fixed tool fixtures')
