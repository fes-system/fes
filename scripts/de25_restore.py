#!/usr/bin/env python3
"""Compare a captured DE25 restore state with its serial-bound baseline.

A normal run (no recovery receipt) accepts a boot-ID change when it is the
only difference. The kit, serial, target, image, bundle, kernel, MAC, mounts,
ready agent, idle runtime and free lease must still match, and the read-only
native state must match the baseline once its boot_id line is put back. The
result records that change in boot_id_changed. Runners that own the baseline
re-record the new boot ID so the next run does not drift.

An explicit recovery receipt stays strict. A boot-ID change is then accepted
only when that receipt binds the before and after boots to the same target: a
J8G serial SysRq reboot, or the B1 image gate
(scripts/powerboat/de25-image-gate.py), whose reboots go through the supported
update, rollback and trial-watchdog paths and end on the baseline image.

A direct-root card (no appliance bootstrap) reports no image hash. Its record
may then name the card-build receipt in `image_identity`: the image check
passes for a state that reports no image only when that receipt file has the
recorded SHA-256 and names the record's image as the card's base. A state that
reports an image hash must still report the record's image.
"""

import argparse
import hashlib
import json
from pathlib import Path
import sys


IMAGE_GATE_COMMAND = 'de25-image-gate'


def read_json(path):
    with Path(path).open(encoding='utf-8') as handle:
        value = json.load(handle)
    if not isinstance(value, dict):
        raise ValueError(f'{path}: expected a JSON object')
    return value


def _stable_native(state):
    text = state.get('native_readonly')
    boot_id = state.get('boot_id')
    if not isinstance(text, str) or not isinstance(boot_id, str) or not boot_id or '\n' in boot_id or '\r' in boot_id:
        return None
    lines = text.splitlines(keepends=True)
    boot_lines = [line for line in lines if line.startswith('boot_id=')]
    if len(boot_lines) != 1 or boot_lines[0].rstrip('\r\n') != f'boot_id={boot_id}':
        return None
    return ''.join(line for line in lines if not line.startswith('boot_id='))


def _baseline_native_hash(state, baseline_boot_id):
    """Reconstruct the baseline bytes, changing only the checked boot ID."""
    if _stable_native(state) is None or not isinstance(baseline_boot_id, str) or not baseline_boot_id:
        return None
    if '\n' in baseline_boot_id or '\r' in baseline_boot_id:
        return None
    text = state['native_readonly']
    if hashlib.sha256(text.encode('utf-8')).hexdigest() != state.get('native_sha256'):
        return None
    lines = text.splitlines(keepends=True)
    reconstructed = ''.join(
        f'boot_id={baseline_boot_id}' + line[len(line.rstrip('\r\n')):]
        if line.startswith('boot_id=') else line
        for line in lines
    )
    return hashlib.sha256(reconstructed.encode('utf-8')).hexdigest()


def _boot_line_count(state):
    text = state.get('native_readonly')
    if not isinstance(text, str):
        return 0
    return sum(1 for line in text.splitlines() if line.startswith('boot_id='))


def _boot_identity_ok(state, baseline):
    """Accept the recorded boot, or a reboot whose native bytes match once it is substituted back."""
    boot = state.get('boot_id')
    recorded = baseline.get('boot_id')
    if not isinstance(boot, str) or not boot or boot != boot.strip() or '\n' in boot or '\r' in boot:
        return False
    if boot == recorded:
        return True
    return _baseline_native_hash(state, recorded) == baseline.get('baseline_state_sha256')


def _native_checks_without_receipt(before, after, baseline):
    """Native-state checks with the boot_id line ignored when both snapshots are well formed.

    A snapshot with a boot_id line that does not match its boot_id field is not a clean reboot.
    Snapshots with no boot_id line keep the raw comparison.
    """
    before_stable = _stable_native(before)
    after_stable = _stable_native(after)
    if before_stable is not None and after_stable is not None:
        recorded = baseline['boot_id']
        expected = baseline['baseline_state_sha256']
        matches = _baseline_native_hash(before, recorded) == expected
        unchanged = before_stable == after_stable
        hash_unchanged = unchanged and _baseline_native_hash(after, recorded) == expected
        return matches, unchanged, hash_unchanged
    if _boot_line_count(before) or _boot_line_count(after):
        return False, False, False
    return (
        before.get('native_sha256') == baseline['baseline_state_sha256'],
        before.get('native_readonly') == after.get('native_readonly'),
        before.get('native_sha256') == after.get('native_sha256'),
    )


def _boot_observation(baseline, before, after):
    base = baseline.get('boot_id')
    before_boot = before.get('boot_id')
    after_boot = after.get('boot_id')
    return {
        'baseline': base,
        'before': before_boot,
        'after': after_boot,
        'changed': before_boot != base or after_boot != base or before_boot != after_boot,
    }


def card_receipt_image(baseline):
    """Whether the record's card-build receipt vouches for its image."""
    identity = baseline.get('image_identity')
    if identity is None:
        return False
    if (not isinstance(identity, dict) or identity.get('kind') != 'card-receipt' or
            not isinstance(identity.get('receipt'), str) or not identity['receipt'] or
            not isinstance(identity.get('receipt_sha256'), str) or len(identity['receipt_sha256']) != 64):
        raise ValueError('invalid DE25 restore image_identity')
    try:
        data = Path(identity['receipt']).read_bytes()
    except OSError:
        return False
    if hashlib.sha256(data).hexdigest() != identity['receipt_sha256']:
        return False
    try:
        receipt = json.loads(data)
    except (UnicodeError, json.JSONDecodeError):
        return False
    return isinstance(receipt, dict) and receipt.get('base_image') == baseline['image_sha256']


def verify(baseline, before, after, recovery=None):
    required = ('kit_id', 'serial', 'target_id', 'image_sha256', 'kit_sw', 'boot_id', 'baseline_state_sha256')
    if baseline.get('schema') != 1 or any(not baseline.get(key) for key in required):
        raise ValueError('invalid DE25 restore baseline')
    checks = {}
    receipt_image = card_receipt_image(baseline)
    if 'image_identity' in baseline:
        checks['image_card_receipt'] = receipt_image
    serial_reboot = recovery is not None
    gate = recovery is not None and recovery.get('command') == IMAGE_GATE_COMMAND
    if serial_reboot:
        bound = (
            recovery.get('schema') == 1 and recovery.get('serial') == baseline['serial'] and
            isinstance(before.get('boot_id'), str) and bool(before['boot_id']) and
            isinstance(after.get('boot_id'), str) and bool(after['boot_id']) and
            recovery.get('before_boot_id') == before['boot_id'] and
            recovery.get('after_boot_id') == after.get('boot_id') and
            recovery.get('after_boot_id') != recovery.get('before_boot_id') and
            recovery.get('target_id') == baseline['target_id']
        )
        if gate:
            serial_reboot = bound and recovery.get('final_image_sha256') == baseline['image_sha256']
        else:
            serial_reboot = (
                bound and
                recovery.get('device') == '/dev/serial/by-id/usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0' and
                recovery.get('command') == 'serial-sysrq-break-b' and
                recovery.get('linux_boot_seen') is True
            )
    for label, state in (('before', before), ('after', after)):
        checks[f'{label}_kit'] = state.get('kit') == baseline['kit_id']
        checks[f'{label}_serial'] = state.get('serial') == baseline['serial']
        checks[f'{label}_target_id'] = state.get('target_id') == baseline['target_id']
        checks[f'{label}_boot_id'] = (_boot_identity_ok(state, baseline) if recovery is None
                                      else serial_reboot)
        health = state.get('host_health') or {}
        target = health.get('target') or {}
        artifacts = target.get('artifacts') or {}
        software = target.get('software') or {}
        checks[f'{label}_ready'] = (state.get('agent_health') or {}).get('ready') is True
        image = artifacts.get('image_sha256')
        checks[f'{label}_image'] = (image == baseline['image_sha256'] or
                                    (image in (None, '') and receipt_image))
        checks[f'{label}_bundle'] = software.get('active_bundle') == baseline['kit_sw']
        checks[f'{label}_runtime_idle'] = (state.get('agent_status') or {}).get('state') == 'idle'
        checks[f'{label}_lease_free'] = (state.get('lease') or {}).get('state') == 'free'
    if recovery is not None:
        checks['native_state_matches_baseline'] = (
            _baseline_native_hash(before, baseline['boot_id']) == baseline['baseline_state_sha256']
        )
        checks['image_gate_receipt' if gate else 'serial_recovery_receipt'] = serial_reboot
        stable_before = _stable_native(before)
        stable_after = _stable_native(after)
        checks['native_state_unchanged'] = stable_before is not None and stable_before == stable_after
        checks['native_state_hash_unchanged'] = (
            checks['native_state_unchanged'] and
            _baseline_native_hash(after, baseline['boot_id']) == baseline['baseline_state_sha256']
        )
    else:
        matches, unchanged, hash_unchanged = _native_checks_without_receipt(before, after, baseline)
        checks['native_state_matches_baseline'] = matches
        checks['native_state_unchanged'] = unchanged
        checks['native_state_hash_unchanged'] = hash_unchanged
    observation = _boot_observation(baseline, before, after)
    return {'passed': all(checks.values()), 'kit_id': baseline['kit_id'], 'serial': baseline['serial'],
            'boot_id_changed': observation['changed'],
            'boot_ids': {key: observation[key] for key in ('baseline', 'before', 'after')},
            'checks': checks}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--baseline', required=True)
    parser.add_argument('--before', required=True)
    parser.add_argument('--after', required=True)
    parser.add_argument('--serial-recovery', help='receipt from a verified J8G serial SysRq reboot or the B1 image gate')
    args = parser.parse_args(argv)
    try:
        result = verify(read_json(args.baseline), read_json(args.before), read_json(args.after),
                        read_json(args.serial_recovery) if args.serial_recovery else None)
    except (OSError, json.JSONDecodeError, ValueError) as error:
        print(f'DE25 restore verification error: {error}', file=sys.stderr)
        return 2
    print(json.dumps(result, indent=2, sort_keys=True))
    return 0 if result['passed'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
