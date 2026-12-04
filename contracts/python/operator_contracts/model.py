"""Provider-independent relay validation and host accounting."""
from .validation import ORDINARY_LIMIT, decode
from .startup import require
from .schema_ids import ENGINE_MODEL_GENERATE_REQUEST_SCHEMA, ENGINE_MODEL_GENERATE_RESULT_SCHEMA

def validate_model_request(protocol, request_raw):
    return protocol._catalog.validate(ENGINE_MODEL_GENERATE_REQUEST_SCHEMA, request_raw)

def validate_model_exchange(protocol, model_raw, request_raw, result_raw):
    validate_model_request(protocol, request_raw)
    result = protocol._catalog.validate(ENGINE_MODEL_GENERATE_RESULT_SCHEMA, result_raw)
    limits = decode(model_raw, ORDINARY_LIMIT)['context_limits']
    check_context_limits(limits)
    b = result['context_budget']
    require(b['input_tokens'] + b['output_tokens'] == b['total_tokens'])
    require(b['requested_completion_tokens'] == limits['maximum_completion_tokens'])
    r = b['reservation']
    require(r['estimated_input_tokens'] + r['buffer_tokens'] <= 2**53-1)
    if r['method'] == 'cl100k-json-4k-v1':
        require('fallback_reason' not in r and r['input_tokens'] == min(limits['maximum_prompt_tokens'], r['estimated_input_tokens'] + r['buffer_tokens']))
    else:
        require(r.get('fallback_reason') in ('counting_failed','counting_timeout') and r['estimated_input_tokens'] == 0 and r['buffer_tokens'] == 0 and r['input_tokens'] == limits['maximum_prompt_tokens'])
    require(b['reserved_tokens'] == r['input_tokens'] + limits['maximum_completion_tokens'])
    require(b['input_tokens'] <= limits['maximum_prompt_tokens'] and b['output_tokens'] <= limits['maximum_completion_tokens'])
    require(b['budget_overrun_tokens'] == 0 or b['remaining_model_tokens'] == 0)
    require(b['remaining_prompt_tokens'] == limits['maximum_prompt_tokens'] - b['input_tokens'])
    require(b['near_prompt_limit'] == (b['input_tokens'] >= limits['warning_threshold_tokens']))
    return result

def check_context_limits(limits):
    require(type(limits) is dict and all(type(limits.get(k)) is int for k in
        ('maximum_prompt_tokens','maximum_completion_tokens','warning_threshold_tokens')))
    require(0 < limits['warning_threshold_tokens'] <= limits['maximum_prompt_tokens'])
    require(0 < limits['maximum_completion_tokens'] <= 2**53-1-limits['maximum_prompt_tokens'])
