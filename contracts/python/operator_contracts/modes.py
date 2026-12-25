"""Campaign modes: which need a live target, and what the others may use."""
from .pqc import CONNECTION_PROBE
from .startup import require

MODE_ATTACK_SIMULATION = 'attack-simulation'
MODE_PQC_TESTING = 'pqc-testing'
MODE_CODE_REVIEW = 'code-review'
MODE_ARTIFACT_GENERATION = 'artifact-generation'
# These test a live target. The others work from supplied material and finish with files.
TESTING_MODES = (MODE_ATTACK_SIMULATION, MODE_PQC_TESTING)
# These read the frozen source copy. A campaign permits all or none.
SOURCE_OPERATIONS = ('engine.source_list', 'engine.source_read', 'engine.source_search')
# What a campaign without a live target may use besides those.
_WITHOUT_TARGET = ('engine.artifact_begin', 'engine.artifact_commit', 'engine.artifact_put_part',
                   'engine.diagnostic_report', 'engine.finish', 'engine.model_generate', 'engine.record_append')


def check_mode(context):
    """Link the frozen operations and limits to the mode."""
    mode, operations = context['mode'], context['operations']
    testing = mode in TESTING_MODES
    source = [op for op in operations if op in SOURCE_OPERATIONS]
    require(testing or all(op in _WITHOUT_TARGET for op in operations if op not in SOURCE_OPERATIONS))
    require((CONNECTION_PROBE in operations) == (mode == MODE_PQC_TESTING))
    require(not source or not testing and len(source) == len(SOURCE_OPERATIONS))
    require(('source_reads' in context['limits']['campaign']) == bool(source))
    require(('max_rejected_outputs' in context['limits']['harness']) != testing)


def main_input(context):
    """The submitted bundle, or the brief of a task without a live target."""
    return context['task']['brief'] if 'task' in context else context['scenario_bundle']
