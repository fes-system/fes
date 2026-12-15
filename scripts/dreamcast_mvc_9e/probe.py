"""Inputs for the retained 9e9bf5c85 fitted proof."""
from pathlib import Path
import hashlib
import json
import os
import subprocess

from boards.de25nano.dreamcast import (
    audio_signoff as audio,
    managed,
    signoff as s,
    wet_area_netlist as wn,
    wet_reset as rr,
    wet_sdram as pins,
)
from boards.de25nano.package.export_core_package import verify_record_source_at_revision
from boards.de25nano.scanout import async_inputs, machine_findings as mf, output_reset

M = Path(os.environ['M'])
D = M / 'boards/de25nano/dreamcast'
native = Path(os.environ['MVC_NATIVE'])
P = native / 'managed' / s.CONTROLLER_PROJECT
B = Path(os.environ['B'])
vendor = Path(os.environ['MVC_QUARTUS'])
tool = vendor / 'quartus/bin/quartus_sta'
record = json.loads((native / 'build-inputs.json').read_bytes())
q = (P / 'output_files/golden_top.tq.drc.signoff.rpt').read_text()

def sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()

def inv(directory):
    assert not any(path.is_symlink() for path in directory.rglob('*'))
    return {str(path.relative_to(directory)): sha(path) for path in directory.rglob('*') if path.is_file()}
