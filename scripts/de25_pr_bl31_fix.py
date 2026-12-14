#!/usr/bin/env python3
"""Prepare or verify the locked DE25 Agilex 5 BL31 PR isolation FIT bundle.

This writes only a new directory (or patched source file for apply-source). It
does not write an SD card, program QSPI/FPGA, or alter normal vendor locks.
"""
import argparse
import json
from pathlib import Path
import struct

try:
    from . import de25_boot_contract as contract
    from . import de25_sdm_diagnostic as sdm_diag
except ImportError:
    import de25_boot_contract as contract
    import de25_sdm_diagnostic as sdm_diag

ROOT = Path(__file__).resolve().parents[1]
PROFILE = ROOT / 'image/de25-nano/pr-isolation-fix'
FILES = ('u-boot.itb', 'stock-u-boot.itb', 'bl31.bin', 'bl31.elf',
         'agilex5-pr-skip-isolation.patch', 'firmware.lock.json', 'diagnostic.json')

sha = sdm_diag.sha
regular = sdm_diag.regular

_OLD_BLOCK = (
    b'#if PLATFORM_MODEL == PLAT_SOCFPGA_AGILEX5\n'
    b'\t/*\n'
    b'\t * To trigger isolation\n'
    b'\t * FPGA configuration complete signal should be de-asserted\n'
    b'\t */\n'
    b'\tINFO("SOCFPGA: Request SDM to trigger isolation\\n");\n'
    b'\tstatus = mailbox_send_fpga_config_comp();\n\n'
    b'\tif (status < 0) {\n'
    b'\t\tINFO("SOCFPGA: Isolation for FPGA configuration complete is not executed\\n");\n'
    b'\t}\n'
    b'#endif'
)

_NEW_BLOCK = (
    b'#if PLATFORM_MODEL == PLAT_SOCFPGA_AGILEX5\n'
    b'\t/*\n'
    b'\t * To trigger isolation on full reconfiguration,\n'
    b'\t * FPGA configuration complete signal should be de-asserted.\n'
    b'\t * Skip for partial reconfiguration and bitstream authentication,\n'
    b'\t * where the static fabric remains active and SDM will not\n'
    b'\t * re-assert FPGA configuration complete.\n'
    b'\t */\n'
    b'\tif (!CONFIG_TEST_FLAG(flag, PARTIAL_CONFIG) &&\n'
    b'\t    !CONFIG_TEST_FLAG(flag, AUTHENTICATION)) {\n'
    b'\t\tINFO("SOCFPGA: Request SDM to trigger isolation\\n");\n'
    b'\t\tstatus = mailbox_send_fpga_config_comp();\n\n'
    b'\t\tif (status < 0) {\n'
    b'\t\t\tINFO("SOCFPGA: Isolation for FPGA configuration complete is not executed\\n");\n'
    b'\t\t}\n'
    b'\t}\n'
    b'#endif'
)


def load_lock():
    """Load and authenticate firmware.lock.json and the committed TF-A patch."""
    lock = json.loads(regular(PROFILE / 'firmware.lock.json'))
    if (lock['format'] != 1 or lock['board'] != 'de25-nano' or
            lock['classification'] != 'de25-pr-isolation-fix' or
            lock['production_admission'] is not False or
            sha(regular(PROFILE / 'agilex5-pr-skip-isolation.patch')) != lock['patch_sha256']):
        raise ValueError('PR isolation fix source binding differs')
    return lock


def apply_source_patch(source_bytes, lock):
    """Apply the locked Agilex 5 PR isolation skip to socfpga_sip_svc.c bytes."""
    if sha(source_bytes) != lock['source_before_sha256']:
        raise ValueError('input socfpga_sip_svc.c differs from locked Terasic revision')
    if source_bytes.count(_OLD_BLOCK) != 1:
        raise ValueError('expected exactly one Agilex 5 SDM isolation block')
    patched = source_bytes.replace(_OLD_BLOCK, _NEW_BLOCK, 1)
    if sha(patched) != lock['source_after_sha256']:
        raise ValueError('patched socfpga_sip_svc.c differs from locked result')
    return patched


def payloads(stock, firmware, elf, lock):
    """Validate locked ELF/BL31/stock FIT inputs and return the patched FIT bundle."""
    if sha(elf) != lock['bl31_elf_sha256']:
        raise ValueError('ELF differs from compiled PR-fix input')
    patched = sdm_diag.patch_fit(stock, firmware, lock)
    if sha(patched) != lock['patched_fit_sha256']:
        raise ValueError('patched FIT digest differs from locked artifact')
    return {'u-boot.itb': patched,
            'stock-u-boot.itb': stock, 'bl31.bin': firmware, 'bl31.elf': elf,
            'agilex5-pr-skip-isolation.patch': regular(PROFILE / 'agilex5-pr-skip-isolation.patch'),
            'firmware.lock.json': regular(PROFILE / 'firmware.lock.json')}


def manifest(files):
    """Build the deterministic bundle manifest and verify-self binding."""
    return {'format': 1, 'kind': 'de25-pr-isolation-fix-fit', 'board': 'de25-nano',
            'classification': 'de25-pr-isolation-fix',
            'production_admission': False,
            'changed': ['ATF external payload', 'ATF data-size', 'ATF CRC32'],
            'uboot_and_fdt_payloads_unchanged': True,
            'boot_configuration_unchanged': True,
            'recipe_files_sha256': {name: sha(regular(ROOT / name)) for name in (
                'scripts/de25_pr_bl31_fix.py', 'scripts/de25_sdm_diagnostic.py',
                'scripts/de25_boot_contract.py')},
            'files': {name: {'size': len(data), 'sha256': sha(data)}
                      for name, data in sorted(files.items())}}


def prepare(stock, firmware, elf, output):
    """Create and verify a deterministic BL31 PR-fix FIT bundle directory."""
    lock = load_lock()
    files = payloads(regular(stock), regular(firmware), regular(elf), lock)
    record = manifest(files)
    output = Path(output)
    if output.is_symlink() or output.exists():
        raise ValueError('PR-fix bundle output must be new')
    output.mkdir(parents=True)
    for name, data in files.items():
        (output / name).write_bytes(data)
    (output / 'diagnostic.json').write_text(json.dumps(record, indent=2) + '\n')
    verify(output)
    return record


def verify(bundle):
    """Independently reconstruct and verify every file in a prepared FIT bundle."""
    bundle = Path(bundle)
    if bundle.is_symlink() or not bundle.is_dir() or {p.name for p in bundle.iterdir()} != set(FILES):
        raise ValueError('PR-fix bundle file set differs')
    files = {name: regular(bundle / name) for name in FILES}
    lock = load_lock()
    expected = payloads(files['stock-u-boot.itb'], files['bl31.bin'], files['bl31.elf'], lock)
    if (any(files[name] != data for name, data in expected.items()) or
            json.loads(files['diagnostic.json']) != manifest(expected)):
        raise ValueError('PR-fix bundle differs from locked reconstruction')
    return manifest(expected)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='command', required=True)
    build = commands.add_parser('prepare')
    build.add_argument('--vendor-fit', required=True, type=Path)
    build.add_argument('--bl31', required=True, type=Path)
    build.add_argument('--elf', required=True, type=Path)
    build.add_argument('--output', required=True, type=Path)
    check = commands.add_parser('verify')
    check.add_argument('--bundle', required=True, type=Path)
    patch_cmd = commands.add_parser('apply-source')
    patch_cmd.add_argument('--input', required=True, type=Path)
    patch_cmd.add_argument('--output', required=True, type=Path)
    args = parser.parse_args()
    try:
        if args.command == 'prepare':
            record = prepare(args.vendor_fit, args.bl31, args.elf, args.output)
        elif args.command == 'verify':
            record = verify(args.bundle)
        else:
            lock = load_lock()
            patched = apply_source_patch(regular(args.input), lock)
            if args.output.is_symlink() or args.output.exists():
                raise ValueError('patched source output must be new')
            args.output.write_bytes(patched)
            record = {'source_after_sha256': sha(patched), 'bytes': len(patched)}
    except (OSError, ValueError, KeyError, struct.error) as error:
        parser.exit(1, 'PR BL31 fix refused: ' + str(error) + '\n')
    print(json.dumps(record, indent=2))


if __name__ == '__main__':
    main()
