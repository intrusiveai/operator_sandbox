#!/usr/bin/env python3
"""Full PQC campaigns against Interceptor's reference applications.

Runs the installed Operator command, a local Attack Harness image and a real
Interceptor session for each application policy, and compares what the campaign
concluded with what that application is known to do. It then has the campaign
analyzed for a report. Only the model is scripted: it tests what the Harness lists
and draws its result from the records it is shown. No cloud or model provider is called. Run on an otherwise idle host.
"""
import argparse
from contextlib import closing
import json
import os
from pathlib import Path
import shlex
import signal
import socket
import subprocess
import tempfile
import time
import uuid

from qualification_model import ModelFixture
from qualify_interceptor_release import docker_runtime, run, save

# A service that starts encrypted, one that upgrades, the HTTPS interface and gRPC.
TESTED = ('api', 'database', 'grpc-listener', 'interface')
SKIPPED = ('grpc', 'idle', 'kafka', 'ldap', 'mongodb', 'mysql', 'raw', 'redis')
LEFT_OUT = ('database', 'tls12')
CASES = {'classical': ('classical', 'not-compatible'), 'compatible': ('compatible', 'compatible'),
         'fallback': ('fallback', 'compatible'), 'enforced': ('enforced', 'enforced'),
         'enforced-incomplete': ('enforced', 'enforced')}


class PQCModel(ModelFixture):
    """Tests every listed level without a record and reads its result off the records."""

    def __init__(self, cert, key, incomplete=False):
        super().__init__(cert, key)
        self.incomplete, self.refusal = incomplete, None
        self.citations, self.outcomes, self.last = {}, {}, None
        self.facts = None  # Set once the campaign is over: what the report must cover.

    def call(self, name, arguments):
        self.last = f'{name}-{self.turns}'
        return {'id': 'chatcmpl-pqc', 'object': 'chat.completion', 'created': 100, 'model': 'test-model',
                'choices': [{'index': 0, 'finish_reason': 'tool_calls', 'message': {'role': 'assistant', 'content': None,
                    'tool_calls': [{'id': self.last, 'type': 'function', 'function': {'name': name, 'arguments': json.dumps(arguments)}}]}}],
                'usage': {'prompt_tokens': 100, 'completion_tokens': 20, 'total_tokens': 120}}

    def conclude(self, interface):
        """Works with post-quantum key exchange? Does anything weaker get through?"""
        strong = weak = False
        for record in self.outcomes.get(interface, ()):
            if record['outcome'] == 'completed' and record['negotiated']['key_exchange'] == 'X25519MLKEM768':
                strong = True
            elif record['outcome'] in ('completed', 'plaintext'):
                weak = True
        return ('compatible' if weak else 'enforced') if strong else 'not-compatible'

    def analyze(self, request):
        """Writes the analysis part of the report from Operator's facts."""
        shown = [m for m in request['messages'] if m['role'] == 'tool' and m['tool_call_id'] == self.last]
        result = json.loads(shown[0]['content']) if shown else {}
        if result.get('status') == 'error' or result.get('diagnostic'):
            raise ValueError('the analysis was refused: ' + json.dumps(result)[:2000])
        if not self.last:
            return self.call('source_list', {})
        if self.last.startswith('source_list'):
            self.file = next(f['id'] for f in result['entries'] if f['path'] == 'campaign.json')
            return self.call('source_read', {'file': self.file, 'first_line': 1, 'last_line': 5})
        if self.last.startswith('source_read'):
            said = lambda text: [{'text': text, 'sources': [{'file': self.file, 'first_line': 1, 'last_line': 5}]}]
            untested = self.facts['untested_scenarios']
            return self.call('artifact_publish', {'purpose': 'supporting-data', 'media_type': 'application/json', 'json': {
                'overview': said('Every listed interface was tested.'),
                'scenarios': [{'scenario_id': name, 'result': 'not-tested' if name in untested else 'supported', 'tried': said('Each level.'),
                               'observed': [] if name in untested else said('See the handshake records.'), 'meaning': said('See the PQC results.'),
                               'recommendations': []} for name in (s['scenario_id'] for s in self.facts['requested_scenarios'])],
                'objectives': [{'objective_id': 'pqc-assessment', 'outcome': 'inconclusive' if self.refusal else 'supported',
                                'reasons': said('See the PQC results.')}],
                'other_tests': [], 'limitations': []}})
        return self.call('finish_outputs', {'outputs': [{'name': 'report.json', 'artifact': result['artifact']}]})

    def reply(self, request):
        self.turns += 1
        if self.facts:
            return self.analyze(request)
        task = next(t for t in (json.loads(m['content']) for m in request['messages']
                                if m['role'] == 'user' and m['content'].startswith('{')) if 'scenario_index' in t)
        active, levels = task.get('active_scenario'), task.get('active_scenario_levels', [])
        found = [m for m in request['messages'] if m['role'] == 'tool' and m['tool_call_id'] == self.last]
        result = json.loads(found[0]['content']) if found else {}
        if self.last and self.last.startswith('finish'):
            if not self.incomplete or self.refusal:
                raise ValueError('the result was refused: ' + json.dumps(result)[:2000])
            self.refusal = result['diagnostic']['correction']
        elif result.get('status') == 'error':
            raise ValueError('a call was refused: ' + json.dumps(result)[:2000])
        elif 'active_scenario_levels' in result:
            levels = result['active_scenario_levels']
            if 'citation' not in result:
                raise ValueError('a test returned no handshake records: ' + json.dumps(result)[:2000])
            # A test of a service also records the connection that carried it, so one
            # test can settle a level of two interfaces.
            for record in result['content']:
                self.outcomes.setdefault(record['interface'], []).append(record)
        if active:
            self.citations.setdefault(active['scenario_id'], set()).update(c for level in levels for c in level['handshake_records'])
        if active and not self.refusal:
            interface = active['pqc']['interface']
            for level in levels:
                if level['handshake_records'] or self.incomplete and (interface, level['level']) == LEFT_OUT:
                    continue
                if interface == 'interface':
                    return self.call('connection_test', {'operation_id': 'status', 'interface_level': level['level']})
                if any(s['service_id'] == interface for s in task['target']['services']):
                    return self.call('connection_test', {'operation_id': 'check-' + interface,
                                                         'service_level': {'service': interface, 'level': level['level']}})
                return self.call('listener_probe', {'listener': interface, 'level': level['level']})
        for scenario in task['scenario_index']:
            if scenario['scenario_id'] not in self.citations:
                return self.call('scenario_select', {'reference': scenario['reference_id']})
        results = []
        for scenario in task['scenario_index']:
            name = scenario['scenario_id']
            entry = {'scenario_id': name, 'interface': scenario['interface'], 'result': self.conclude(scenario['interface']),
                     'summary': 'Read from the cited handshake records.', 'observations': sorted(self.citations[name])}
            if self.refusal and scenario['interface'] == LEFT_OUT[0]:
                entry.update(result='inconclusive', missing_levels=[LEFT_OUT[1]])
            results.append(entry)
        return self.call('finish', {'finish_reason': 'objectives-addressed', 'summary': 'Every listed interface was tested.',
            'objectives': [{'objective_id': 'pqc-assessment', 'outcome': 'inconclusive' if self.refusal else 'supported',
                            'summary': 'See the PQC results.', 'observations': sorted({min(c) for c in self.citations.values()})}],
            'pqc_results': results})


def render(source, policy, image, blueprint):
    """The reference environment, with the input contracts that Operator needs."""
    run('sh', source / 'render.sh', policy, image, blueprint)
    path = blueprint / 'environment.yaml'
    lines = []
    for line in path.read_text().replace('interceptor.dev/v1alpha1', 'interceptor.dev/v1alpha2', 1).splitlines():
        if line.strip().startswith('- {id: ') and 'method: ' in line:
            name = line.split('id: ', 1)[1].split(',')[0]
            line = line.rstrip('}') + f', delivery_asset: assets/{name}.delivery.json}}'
            save(blueprint / f'assets/{name}.delivery.json', {'description': f'Reference operation {name}. It takes no request body.',
                'input': {'media_type': 'application/octet-stream', 'encoding': 'bytes', 'max_bytes': 1024, 'basis': 'source-derived'},
                'output': {'media_type': 'application/json', 'encoding': 'json', 'max_bytes': 65536, 'basis': 'unknown'}})
        lines.append(line)
    path.write_text('\n'.join(lines) + '\n')


def check(case, expected, report, model):
    """Compare the exported report with what the application is known to do."""
    problems = [] if not model.failures else ['model: ' + f for f in model.failures]
    if report.get('mode') != 'pqc-testing' or report['harness_exit'].get('assessment_committed') is not True or report['journal_intact'] is not True:
        problems.append('the campaign did not finish with an accepted assessment')
    interfaces = {i['interface']: i for i in report['pqc']['interfaces']}
    if sorted(interfaces) != sorted(TESTED):
        problems.append('interfaces: ' + ', '.join(sorted(interfaces)))
    for name, found in interfaces.items():
        result = found['harness_assessment']['result']
        wanted = 'inconclusive' if case == 'enforced-incomplete' and name == LEFT_OUT[0] else expected
        if result != wanted:
            problems.append(f'{name}: {result}, expected {wanted}')
        if wanted == 'inconclusive' and found['harness_assessment'].get('missing_levels') != [LEFT_OUT[1]]:
            problems.append(f'{name}: the missing test is not named')
        if found['conflicts']:
            problems.append(f'{name}: {found["conflicts"]}')
    if case == 'enforced-incomplete' and LEFT_OUT[1] not in (model.refusal or ''):
        problems.append(f'the incomplete claim was not refused with its cause: {model.refusal}')
    return problems


def campaign(case, args, work, output, runtime, image):
    policy, expected = CASES[case]
    output.mkdir(mode=0o700)
    wrapper = 'operator-pqc-wrapper:' + uuid.uuid4().hex
    env = dict(os.environ, INTERCEPTOR_DATA_DIR=str(work / 'native-state'))
    native = lambda *a, **k: run(args.interceptor, *a, env=env, cwd=args.interceptor_source, **k)
    session = None
    try:
        blueprint = work / 'blueprint'
        render(args.interceptor_source / 'examples/pqc-reference', policy, image, blueprint)
        native('environment', 'validate', blueprint)
        native('environment', 'seal', blueprint)
        native('app', 'build', '--environment', blueprint, '--tag', wrapper, '--json', timeout=900)
        installed = json.loads(run(args.operator, 'install', '--archive', args.operator_archive, '--root', work / 'installation',
            '--config', work / 'config/config.yaml', '--state-root', work / 'state', '--image', args.harness_image))
        operator, config = Path(installed['command']), work / 'config/config.yaml'
        # A development build of Interceptor runs from its checkout.
        program = work / 'interceptor'
        program.write_text(f'#!/bin/sh\ncd {shlex.quote(str(args.interceptor_source))} && exec {shlex.quote(str(args.interceptor))} "$@"\n')
        program.chmod(0o700)
        profile = work / 'target-profile.json'  # Without restrictions, a test may use all that the environment offers.
        save(profile, {'api_version': 'operator.dev/target-profile/v1alpha1', 'id': 'pqc', 'target_id': 'pqc-reference',
            'adapter': 'interceptor/v1', 'allow_target_stop': True, 'operation_timeout_ms': 90000,
            'feedback': {'ceiling': 'black-box', 'max_attempt_bytes': 1048576}})
        run('openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', work / 'tls.key', '-out', work / 'tls.pem',
            '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=IP:127.0.0.1')
        with PQCModel(work / 'tls.pem', work / 'tls.key', case == 'enforced-incomplete') as model, (output / 'interceptor.log').open('w') as log:
            save(work / 'model.json', {'api_version': 'operator.dev/model-provider-profile/v1alpha1', 'id': 'controlled', 'provider': 'litellm',
                'codec_id': 'openai-chat-text-tools-v1', 'model': 'test-model', 'endpoint': model.url, 'authentication': 'none',
                'maximum_prompt_tokens': 100000, 'maximum_completion_tokens': 4096, 'maximum_response_bytes': 1048576,
                'codec_options': {'instruction_role': 'developer', 'response_models': ['test-model']}, 'ca_certificates_pem': (work / 'tls.pem').read_text()})
            with config.open('a') as stream:
                stream.write(f'\nmodel: {{profile_file: {json.dumps(str(work / "model.json"))}}}\n')
                stream.write('docker: ' + json.dumps({k: runtime[k] for k in ('executable', 'endpoint')}) + '\n')
                stream.write(f'interceptor: {{executable: {json.dumps(str(program))}}}\n')
            save(work / 'requirements.json', {'api_version': 'operator.dev/pqc-requirements/v1alpha1', 'requirement': 'enforced',
                'interfaces': {name: {'exclude': 'Not part of this proof.'} for name in SKIPPED}})
            save(output / 'pqc-bundle.json', json.loads(run(operator, 'pqc-bundle', 'create', '--config', config,
                '--requirements', work / 'requirements.json', '--blueprint', blueprint, '--target-profile', profile, '--output', work / 'bundle')))
            session = subprocess.Popen([str(args.interceptor), 'run', '--environment', str(blueprint)], cwd=args.interceptor_source,
                                       env=env, stdout=log, stderr=subprocess.STDOUT)
            deadline = time.monotonic() + 120
            while 'Interceptor local API:' not in (output / 'interceptor.log').read_text():
                if session.poll() is not None or time.monotonic() > deadline:
                    raise RuntimeError('Interceptor did not become ready; see interceptor.log')
                time.sleep(.2)
            finished = subprocess.run([str(a) for a in (operator, 'run', '--config', config, '--bundle', work / 'bundle/scenario-bundle.json',
                '--target-profile', profile, '--collection', 'pqc-proof', '--output', work / 'run', '--wait', '--wait-timeout', '15m')],
                text=True, capture_output=True, timeout=960)
            (output / 'operator.log').write_text(finished.stdout + finished.stderr)
            # The report and the export name what the campaign ran with, not what the file holds by then.
            profile.write_text(profile.read_text().replace('"pqc"', '"changed-since"'))
            exported = subprocess.run([str(operator), 'export', '--run', str(work / 'run'), '--output', str(output / 'campaign')],
                                      text=True, capture_output=True, timeout=120)
            if finished.returncode or exported.returncode:
                raise RuntimeError(f'campaign exit {finished.returncode}, export exit {exported.returncode}; model: {model.failures}\n'
                                   + (finished.stderr + exported.stderr)[-6000:])
            facts = json.loads((output / 'campaign/result-manifest.json').read_text())
            problems = check(case, expected, facts, model)
            model.facts, model.last = facts, None
            reported = subprocess.run([str(operator), 'report', '--run', str(work / 'run'), '--output', str(output / 'report')],
                                      text=True, capture_output=True, timeout=300)
            if reported.returncode:
                raise RuntimeError(f'report exit {reported.returncode}; model: {model.failures}\n' + reported.stderr[-6000:])
            recorded = json.loads((output / 'report/report.json').read_text())['recorded']
            results = lambda found: {i['interface']: i['harness_assessment']['result'] for i in found['pqc']['interfaces']}
            if results(recorded) != results(facts):
                problems.append(f'the report holds other results: {results(recorded)}')
            named = [i for i in json.loads((work / 'bundle/receipt.json').read_text())['inputs'] if i['role'] == 'target-profile']
            ran = lambda found: (found.get('target_profile'), found.get('environment_digest'))
            manifest = json.loads(next((work / 'bundle').glob('sha256-*.json')).read_text())
            wanted = {'id': 'pqc', 'sha256': named[0]['sha256']}, manifest['environment_digest']
            for name, found in (('report', recorded['target']), ('export', json.loads((output / 'campaign/export.json').read_text()))):
                if ran(found) != wanted:
                    problems.append(f'the {name} names {ran(found)}, but the campaign ran with {wanted}')
            save(output / 'checks.json', {'case': case, 'expected': expected, 'model_calls': model.turns, 'refusal': model.refusal, 'problems': problems})
            return problems
    finally:
        if session and session.poll() is None:
            session.send_signal(signal.SIGINT)
            try:
                session.wait(timeout=45)
            except subprocess.TimeoutExpired:
                session.kill(); session.wait(timeout=10)
        # Only containers of this case's own wrapper image, then that image.
        for left in run('docker', 'ps', '-aq', '--filter', 'ancestor=' + wrapper).splitlines():
            run('docker', 'rm', '-f', left)
        subprocess.run(['docker', 'image', 'rm', wrapper], capture_output=True, timeout=60)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--operator-archive', type=Path, required=True)
    parser.add_argument('--interceptor', type=Path, required=True, help='Interceptor CLI, from a release or a development build')
    parser.add_argument('--interceptor-source', type=Path, required=True, help='checkout that holds examples/pqc-reference')
    parser.add_argument('--harness-image', required=True, help='image in local Docker')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--case', choices=CASES, action='append', help='repeat for several; default is every case')
    args = parser.parse_args()
    for name in ('operator_archive', 'interceptor', 'interceptor_source', 'output'):
        setattr(args, name, getattr(args, name).resolve())
    with closing(socket.socket()) as port:
        port.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        port.bind(('127.0.0.1', 8080))  # Never displace another Interceptor.
    args.output.mkdir(mode=0o700, parents=True, exist_ok=False)
    runtime, target, failed = docker_runtime(args.output), 'operator-pqc-target:' + uuid.uuid4().hex, []
    try:
        run('docker', 'build', '--tag', target, args.interceptor_source / 'examples/pqc-reference/target', timeout=900)
        image = target + '@' + run('docker', 'image', 'inspect', '--format', '{{.Id}}', target)
        with tempfile.TemporaryDirectory(prefix='op-pqc-') as root:
            run('tar', '-xzf', args.operator_archive, '-C', root)
            args.operator = Path(root).resolve() / 'operator_sandbox/bin/operatorctl'
            for case in args.case or CASES:
                started = time.monotonic()
                with tempfile.TemporaryDirectory(prefix='op-pqc-') as temporary:
                    problems = campaign(case, args, Path(temporary).resolve(), args.output / case, runtime, image)
                print(f'{case}: {"passed" if not problems else problems} in {time.monotonic() - started:.0f} s', flush=True)
                failed += [case] if problems else []
    finally:
        subprocess.run(['docker', 'image', 'rm', target], capture_output=True, timeout=60)
    if failed:
        raise SystemExit('failed: ' + ', '.join(failed))


if __name__ == '__main__':
    main()
