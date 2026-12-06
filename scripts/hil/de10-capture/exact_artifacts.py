"""Identify the unchanged, previously sealed and accepted FPGA artifact independently of new userspace."""
import argparse
import hashlib
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT/'sources/misteross'))
from scripts.core_package import read_package

REVISION = '7ae9a37f3d279214f4f814282ad690ada8d884a0'
PACKAGE = '41a5e87c0a3c5b877c5b3c94a253f72b06a1f6fbba8774db44a20c95d4022c81'
PAYLOAD = '9ae10afa3a3dccd0a3d1fc4fe8f16bfff5fa5caded39a237af9c7009586c4e78'
ARCHIVE = '8c057e1020f51fbfc856908ef48610f01de7c9d70008fe82591e0d05568fbd1d'
RECEIPT = '9221e7e60e96b4c3bcef6d8b5cf661e6a97279c646d29de4ba8db48e796b589c'
BUILD = '345d9930188ab4f896229e0f1869a3db'
MARKER = {'id':'fes.capture.pc386-native','major':1,'minor':0}


def digest(path):
    with path.open('rb') as f:
        return hashlib.file_digest(f, 'sha256').hexdigest()


def verify(pkg, source):
    if digest(source) != RECEIPT or digest(pkg) != ARCHIVE:
        raise ValueError('retained seal-evidence.json or immutable archive failed SHA-256')
    evidence = json.loads(source.read_bytes())
    obj = read_package(pkg)
    f = obj.fields
    identity = (evidence['revision'], evidence['package_id'], evidence['rbf_sha256'],
                evidence['archive_sha256'], evidence['build_id'])
    if (identity != (REVISION, PACKAGE, PAYLOAD, ARCHIVE, BUILD)
            or obj.package_id != PACKAGE or pkg.name != PACKAGE+'.fcore' or f['format'] != 2
            or f['core']['id'] != 'fes.pc386' or f['target']['platform'] != 'de10_nano'
            or f['target']['programming_profile'] != 'fes-gp-v1'
            or f['abi'] != {'id':'fes.computer','major':1,'minor':1}
            or f['build']['revision'] != REVISION or f['build']['id'] != BUILD
            or f['payload']['sha256'] != PAYLOAD
            or [i for i in f['interfaces'] if i['id']==MARKER['id']] != [MARKER | {'required':False}]):
        raise ValueError('retained archive, capture eligibility and registered producer evidence disagree')
    return dict(core_source_commit=REVISION, package_id=PACKAGE, archive_sha256=ARCHIVE,
                payload_sha256=PAYLOAD, build_id=BUILD, active_interface=MARKER, seal_receipt_sha256=RECEIPT)


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('archive',type=Path)
    p.add_argument('seal_evidence',type=Path)
    a = p.parse_args()
    print(json.dumps(verify(a.archive, a.seal_evidence),sort_keys=True))
