"""Campaign modes, feedback kinds and the usable handshake record rule."""
MODE_ATTACK_SIMULATION = 'attack-simulation'
MODE_PQC_TESTING = 'pqc-testing'
CONNECTION_PROBE = 'engine.connection_probe'
HANDSHAKE_KIND = 'transport_handshake'

# In contract order. Handshake records say how a connection was encrypted, not
# what the target or an oracle did, so every profile may return them.
FEEDBACK_KINDS = {
    'black-box': ('target_output', HANDSHAKE_KIND),
    'diagnostic': ('target_output', 'operation_error', 'injection_delivery', HANDSHAKE_KIND),
    'oracle-assisted': ('target_output', 'operation_error', 'injection_delivery', 'oracle_outcome', HANDSHAKE_KIND),
}


def usable_handshake(record, interface, level):
    """Whether a handshake record shows how an interface behaved at a level.

    A connection that ended inside Interceptor for its own reasons, such as a
    level switch closing it, shows nothing.
    """
    if record.get('interface') != interface or record.get('level') != level:
        return False
    failure = record.get('failure') or {}
    return not (record.get('outcome') == 'failed' and failure.get('category') == 'other' and failure.get('origin') == 'local')
