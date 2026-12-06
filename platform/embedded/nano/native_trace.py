"""Decode the bounded Nano serial probe; this is observation, not attestation.

The expected build ID and owner seed come from the checked matched build.
No device, programmer, firmware or filesystem operations are performed here.
"""

import importlib
import importlib.util
from pathlib import Path
import sys

_HERE = Path(__file__).resolve().parent


def _import_rules():
    if __package__:
        return importlib.import_module(f'{__package__}.native_trace_rules')
    if str(_HERE) in sys.path:
        return importlib.import_module('native_trace_rules')
    cache_name = '_native_trace_sibling_native_trace_rules'
    cached = sys.modules.get(cache_name)
    if cached is not None:
        return cached
    spec = importlib.util.spec_from_file_location(cache_name, _HERE / 'native_trace_rules.py')
    module = importlib.util.module_from_spec(spec)
    sys.modules[cache_name] = module
    spec.loader.exec_module(module)
    return module


_rules = _import_rules()
_load_sibling = _rules.load_sibling
_boot = _load_sibling('native_trace_boot')
_config = _load_sibling('native_trace_config')

capability_trace = _rules.capability_trace
fault_status = _boot.fault_status
runtime_startup = _boot.runtime_startup
loader_progress = _boot.loader_progress
call_trace = _boot.call_trace
mmu_trace = _boot.mmu_trace
fat_file_trace = _rules.fat_file_trace
startup_policy = _boot.startup_policy
extract_configuration = _config.extract_configuration
FIXED_PROGRAM_TICKS = _config.FIXED_PROGRAM_TICKS
reader_pattern = _boot.reader_pattern
context_digest = _boot.context_digest
validate_hps_io = _boot.validate_hps_io
extract_reader_trace = _config.extract_reader_trace
validate_reader_trace = _config.validate_reader_trace
decode_menu_trace = _config.decode_menu_trace

MAX_BYTES = _rules.MAX_BYTES
MASTER_RESET = _rules.MASTER_RESET
SD_RESET = _rules.SD_RESET
SD_BUSY = _rules.SD_BUSY
BRIDGES = _rules.BRIDGES
OWNED_FLAGS = _rules.OWNED_FLAGS
AFFINITY_MASK = _rules.AFFINITY_MASK
VENDOR_PHASES = _rules.VENDOR_PHASES
STAGES = _rules.STAGES
LOADER_STAGES = _rules.LOADER_STAGES
ACTIVITY_PHASES = _rules.ACTIVITY_PHASES
H = _rules.H
W = _rules.W
SCRATCH_PATTERN_SHA256 = _rules.SCRATCH_PATTERN_SHA256
SCRATCH_WRITE_PHASES = _rules.SCRATCH_WRITE_PHASES
SCRATCH_WRITE_RULES = _rules.SCRATCH_WRITE_RULES
RULES = _rules.RULES
DECIMAL = _rules.DECIMAL
TEXT = _rules.TEXT
_ComputerContinuation = _rules._ComputerContinuation
checked_scratch_plan = _rules.checked_scratch_plan

decode_native_boot = _boot.decode_native_boot
decode_native_configuration = _config.decode_native_configuration
decode_native_computer_reload = _config.decode_native_computer_reload
decode_native_reader_configuration = _config.decode_native_reader_configuration
