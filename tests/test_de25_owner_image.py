import io
import gzip
import hashlib
import json
import subprocess
import tarfile
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from scripts import de25_owner_image as owner


class CandidateArchiveTests(unittest.TestCase):
    def test_owner_permissions_rule_preserves_all_other_device_rules(self):
        base = b'console root:tty 600 @chmod 600 $MDEV\n$MODALIAS=.* root:root 660 @modprobe "$MODALIAS"\n'
        kernel = {'fes_revision': 'a' * 40, 'files': {'Image': {'sha256': 'b' * 64}},
                  'programming_contract': owner.PROGRAMMING_CONTRACT, 'kernel_notes_sha256': 'e' * 64}
        changes = owner.root_changes({'fes_revision': 'c' * 40}, kernel, 'd' * 40, base)
        import json
        record = json.loads(changes['usr/share/fes/kernel-modules.json'][0])
        self.assertEqual(record['programming_contract'], owner.PROGRAMMING_CONTRACT)
        self.assertEqual(record['kernel_notes_sha256'], 'e' * 64)
        self.assertEqual(changes[owner.NETWORK_ID],
                         ((owner.ROOT / owner.NETWORK_ID_SOURCE).read_bytes(), 0o755))
        self.assertEqual(changes['etc/mdev.conf'], (owner.OWNER_MDEV_RULE + base, 0o644))
        self.assertIn(b'@chmod 600 /dev/fes-de25-scanout', changes['etc/mdev.conf'][0])
        with self.assertRaisesRegex(ValueError, 'already contains'):
            owner.root_changes({'fes_revision': 'c' * 40}, kernel, 'd' * 40, owner.OWNER_MDEV_RULE + base)

    def add(self, archive, name, data=b'payload', **metadata):
        item = tarfile.TarInfo('./' + name)
        for key, value in metadata.items():
            setattr(item, key, value)
        if item.isreg():
            item.size = len(data)
        archive.addfile(item, io.BytesIO(data) if item.isreg() else None)

    def test_vendor_modules_removed_without_changing_library_links_or_data(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            original, output = root / 'source.tar', root / 'candidate.tar'
            with tarfile.open(original, 'w') as archive:
                self.add(archive, 'lib/libc.so.6', b'unchanged libc', mode=0o755, uid=0, gid=0)
                self.add(archive, 'lib/ld.so', type=tarfile.SYMTYPE, linkname='libc.so.6')
                self.add(archive, 'usr/bin/[', type=tarfile.SYMTYPE, linkname='../../bin/busybox')
                self.add(archive, 'usr/bin/[[', type=tarfile.SYMTYPE, linkname='../../bin/busybox')
                self.add(archive, 'lib/modules', type=tarfile.DIRTYPE)
                self.add(archive, 'lib/modules/vendor', type=tarfile.DIRTYPE)
                self.add(archive, 'lib/modules/vendor/driver.ko', b'old module')
                self.add(archive, 'etc/fes-kernel-release', b'old\n')
            additions = {'etc/fes-kernel-release': (b'new\n', 0o644)}
            owner.rewritten_tar(original, output, additions, 1751459412)
            with tarfile.open(output) as archive:
                items = owner.members(archive)
                self.assertFalse(any(n.startswith('lib/modules') for n in items))
                self.assertEqual(archive.extractfile(items['lib/libc.so.6']).read(), b'unchanged libc')
                self.assertEqual(items['lib/libc.so.6'].mode, 0o755)
                self.assertEqual(items['lib/ld.so'].linkname, 'libc.so.6')
                self.assertTrue(items['lib/ld.so'].issym())
                for name in ('usr/bin/[', 'usr/bin/[['):
                    self.assertEqual(items[name].linkname, '../../bin/busybox')
                self.assertEqual(archive.extractfile(items['etc/fes-kernel-release']).read(), b'new\n')
                self.assertEqual(items['etc/fes-kernel-release'].uid, 0)
                self.assertEqual(items['etc/fes-kernel-release'].mtime, 1751459412)
            with tarfile.open(original) as archive:
                self.assertEqual(archive.extractfile('./etc/fes-kernel-release').read(), b'old\n')

    def test_new_network_script_requires_real_init_directory_and_preserves_mode(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            original, output = root / 'source.tar', root / 'candidate.tar'
            for parent_type in (None, tarfile.SYMTYPE, tarfile.DIRTYPE):
                with tarfile.open(original, 'w') as archive:
                    self.add(archive, 'lib/modules/vendor.ko')
                    if parent_type is not None:
                        self.add(archive, 'etc/init.d', type=parent_type, linkname='elsewhere')
                additions = {owner.NETWORK_ID: (b'#!/bin/sh\nexit 0\n', 0o755)}
                if parent_type != tarfile.DIRTYPE:
                    with self.assertRaisesRegex(ValueError, 'directory missing'):
                        owner.rewritten_tar(original, output, additions, 1751459412)
                else:
                    owner.rewritten_tar(original, output, additions, 1751459412)
                    with tarfile.open(output) as archive:
                        item = archive.getmember('./' + owner.NETWORK_ID)
                        self.assertEqual(item.mode, 0o755)
                        self.assertEqual(archive.extractfile(item).read(), additions[owner.NETWORK_ID][0])
                    with self.assertRaisesRegex(ValueError, 'configuration paths missing'):
                        owner.rewritten_tar(original, output, {'etc/unexpected': (b'x', 0o644)}, 1)

    def test_traversal_and_command_characters_are_refused(self):
        for name in ('/etc/passwd', '../outside', './lib/modules/../../etc/shadow', 'x;rm /y', 'name with space'):
            with self.subTest(name=name), self.assertRaises(ValueError):
                owner.canonical_name(name)

    def test_duplicate_archive_path_is_refused(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / 'duplicate.tar'
            with tarfile.open(path, 'w') as archive:
                self.add(archive, 'etc/marker')
                self.add(archive, 'etc/marker')
            with tarfile.open(path) as archive, self.assertRaises(ValueError):
                owner.members(archive)


class KernelIdentityTests(unittest.TestCase):
    def candidate(self, root, enabled, containment=False):
        configuration = ''.join('CONFIG_'+n+'=y\n' for n in owner.kernel.ENABLED)
        configuration += 'CONFIG_LOCALVERSION="-fes-de25-owner"\n'
        if enabled:
            configuration += 'CONFIG_FES_DE25_STATIC_EXPANSION=y\n'
        if containment:
            configuration += 'CONFIG_FES_DE25_SDM_CONTAINMENT=y\n'
        image = bytearray(256)
        image[56:60] = b'ARMd'
        image[128:144] = bytes(range(16))
        image += b'IKCFG_ST'+gzip.compress(configuration.encode(), mtime=0)+b'IKCFG_ED'
        values = {'Image': image, 'kernel.config': configuration.encode(),
                  'de25-owner.dtb': b'test tree', 'vmlinux.symvers': b'test symbols',
                  'System.map': b'ffff0000 T _text\nffff0080 R __start_notes\nffff0090 R __stop_notes\n'}
        for name, data in values.items():
            (root/name).write_bytes(data)
        record = {'format': 1, 'release': owner.kernel.RELEASE, 'candidate_enabled': True,
                  'normal_runtime_admission': 'closed', 'kernel': owner.dep.selected_lock(),
                  'fes_revision': 'a'*40,
                  'suppliers': json.loads((owner.ROOT/owner.PROFILE/'source.json').read_text()),
                  'files': {name: {'sha256': hashlib.sha256(data).hexdigest(), 'size': len(data)}
                            for name, data in values.items()}, 'static_expansion_enabled': enabled,
                  'sdm_containment_enabled': containment}
        if enabled:
            record['static_expansion_contract'] = owner.kernel.STATIC_CONTRACT
            record['hdmi_pr_shell_contract'] = owner.kernel.PERSISTENT_SHELL_CONTRACT
        self.save_candidate(root, record)
        return record

    def save_candidate(self, root, record):
        (root/'kernel-build.json').write_text(json.dumps(record))

    def test_static_image_contract_follows_verified_embedded_kernel_configuration(self):
        for enabled in (False, True):
            with self.subTest(enabled=enabled), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                self.candidate(root, enabled)
                record = owner.selected_kernel(root)
                changes = owner.root_changes({'fes_revision': 'b'*40}, record, 'c'*40, b'')
                manifest = json.loads(changes['usr/share/fes/kernel-modules.json'][0])
                self.assertEqual(manifest.get('static_expansion_contract'),
                                 owner.kernel.STATIC_CONTRACT if enabled else None)
                self.assertEqual(manifest.get('hdmi_pr_shell_contract'),
                                 owner.kernel.PERSISTENT_SHELL_CONTRACT if enabled else None)

    def test_resealed_config_cannot_claim_static_support_absent_from_actual_image(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            record = self.candidate(root, False)
            configuration = (root/'kernel.config').read_bytes()+b'CONFIG_FES_DE25_STATIC_EXPANSION=y\n'
            (root/'kernel.config').write_bytes(configuration)
            record['files']['kernel.config'] = {'sha256': hashlib.sha256(configuration).hexdigest(),
                                               'size': len(configuration)}
            record.update(static_expansion_enabled=True,
                          static_expansion_contract=owner.kernel.STATIC_CONTRACT,
                          hdmi_pr_shell_contract=owner.kernel.PERSISTENT_SHELL_CONTRACT)
            self.save_candidate(root, record)
            with self.assertRaisesRegex(ValueError, 'actual kernel Image'):
                owner.selected_kernel(root)

    def test_containment_mode_must_match_the_embedded_configuration(self):
        for containment in (False, True):
            with self.subTest(containment=containment), tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                record = self.candidate(root, False, containment)
                self.assertEqual(owner.kernel.containment_mode(owner.selected_kernel(root)), containment)
                record['sdm_containment_enabled'] = not containment
                self.save_candidate(root, record)
                with self.assertRaisesRegex(ValueError, 'SDM containment'):
                    owner.selected_kernel(root)

    def test_image_refuses_containment_with_another_service_client(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            record = self.candidate(root, False, True)
            config = (root/'kernel.config').read_bytes()+b'CONFIG_SENSORS_SOC64=y\n'
            (root/'kernel.config').write_bytes(config)
            record['files']['kernel.config'] = {'sha256': hashlib.sha256(config).hexdigest(),
                                               'size': len(config)}
            self.save_candidate(root, record)
            with self.assertRaisesRegex(ValueError, 'exclusive FPGA service: SENSORS_SOC64'):
                owner.selected_kernel(root)

    def test_notes_bind_the_linked_range_and_refuse_ambiguous_or_invalid_inputs(self):
        import hashlib
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            image = bytearray(256)
            image[56:60] = b'ARMd'
            image[128:144] = bytes(range(16))
            (root / 'Image').write_bytes(image)
            symbols = '1000 T _text\n1080 R __start_notes\n1090 R __stop_notes\n'
            (root / 'System.map').write_text(symbols)
            self.assertEqual(owner.kernel_notes(root), hashlib.sha256(bytes(range(16))).hexdigest())
            for broken in (symbols + '1080 R __start_notes\n',
                           symbols.replace('1090', '1200'), symbols.replace('1080', '0ff0'),
                           symbols.replace('1090', '1080')):
                (root / 'System.map').write_text(broken)
                with self.assertRaises(ValueError):
                    owner.kernel_notes(root)
            (root / 'System.map').write_text(symbols)
            image[56] = 0
            (root / 'Image').write_bytes(image)
            with self.assertRaises(ValueError):
                owner.kernel_notes(root)

    def test_pr_bl31_bundle_requires_static_expansion_kernel_and_binds_root_changes(self):
        pr_record = {
            'classification': 'de25-pr-isolation-fix',
            'files': {
                'u-boot.itb': {'sha256': '1' * 64},
                'stock-u-boot.itb': {'sha256': '2' * 64},
                'bl31.bin': {'sha256': '3' * 64},
                'agilex5-pr-skip-isolation.patch': {'sha256': '4' * 64},
            },
        }
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / 'default').mkdir()
            (root / 'static').mkdir()
            self.candidate(root / 'default', False)
            self.candidate(root / 'static', True)
            default_kernel = owner.selected_kernel(root / 'default')
            static_kernel = owner.selected_kernel(root / 'static')
            with self.assertRaisesRegex(ValueError, '--static-expansion'):
                owner.selected_pr_bl31_bundle(root / 'unused-bundle', default_kernel)
            with mock.patch.object(owner.pr_fix, 'verify', return_value=pr_record) as verify:
                self.assertEqual(owner.selected_pr_bl31_bundle(root / 'bundle', static_kernel), pr_record)
                verify.assert_called_once_with(root / 'bundle')
            plain_changes = owner.root_changes({'fes_revision': 'b' * 40}, static_kernel, 'c' * 40, b'')
            self.assertNotIn('pr_bl31_fix', json.loads(plain_changes['usr/share/fes/kernel-modules.json'][0]))
            pr_changes = owner.root_changes({'fes_revision': 'b' * 40}, static_kernel, 'c' * 40, b'', pr_bl31_record=pr_record)
            manifest = json.loads(pr_changes['usr/share/fes/kernel-modules.json'][0])
            self.assertEqual(manifest['pr_bl31_fix'], owner.pr_bl31_summary(pr_record))

    def _minimal_candidate_dir(self, root, *, static_enabled, include_pr_fix):
        root.mkdir(parents=True, exist_ok=True)
        kdir = root / 'k'
        kdir.mkdir()
        self.candidate(kdir, static_enabled)
        krec = owner.selected_kernel(kdir)
        base_mdev = b'console root:tty 600 @chmod 600 $MDEV\n'
        lock = owner.pr_fix.load_lock()
        pr_record = None
        if include_pr_fix:
            pr_record = {
                'classification': lock['classification'],
                'files': {
                    'u-boot.itb': {'sha256': lock['patched_fit_sha256']},
                    'stock-u-boot.itb': {'sha256': lock['stock_fit_sha256']},
                    'bl31.bin': {'sha256': lock['bl31_sha256']},
                    'agilex5-pr-skip-isolation.patch': {'sha256': lock['patch_sha256']},
                },
            }
        vendor = owner.boot.load_lock()
        selected = json.loads(json.dumps(vendor))
        selected['prefix_sha256'] = 'p' * 64
        boot_dir = root / 'boot'
        (boot_dir / 'factory-boot').mkdir(parents=True)
        (boot_dir / 'vendor-boot-prefix.bin').write_bytes(b'prefix')
        for row in selected['factory_boot']:
            (boot_dir / 'factory-boot' / row['name']).write_bytes(b'f')
        for row in selected['boot_files']:
            if row['name'] == 'Image':
                data = (kdir / 'Image').read_bytes()
            elif row['name'] == 'socfpga_agilex5_de25_nano.dtb':
                data = (kdir / 'de25-owner.dtb').read_bytes()
            elif row['name'] == 'u-boot.itb' and include_pr_fix:
                data = b'p' * lock['stock_fit_bytes']
            else:
                data = b'v'
            (boot_dir / row['name']).write_bytes(data)
            row.update(size=len(data), sha256=hashlib.sha256(data).hexdigest())
        vendor_expected = json.loads(json.dumps(vendor))
        vendor_expected['boot_files'] = [
            dict(r, size=s['size'], sha256=s['sha256'])
            if not (r['name'] == 'u-boot.itb' and include_pr_fix)
            else {'name': 'u-boot.itb', 'fat_name': r['fat_name'],
                  'size': lock['stock_fit_bytes'], 'sha256': lock['stock_fit_sha256']}
            for r, s in zip(vendor['boot_files'], selected['boot_files'], strict=True)
        ]
        # Force stockFIT lock match on u-boot.itb row for vendor.
        if include_pr_fix:
            vendor_expected['boot_files'] = [
                dict(r, size=lock['stock_fit_bytes'], sha256=lock['stock_fit_sha256'])
                if r['name'] == 'u-boot.itb' else
                dict(r, size=s['size'], sha256=s['sha256'])
                for r, s in zip(vendor['boot_files'], selected['boot_files'], strict=True)
            ]
        # Keep non-FIT sizes/hashes equal between vendor and selected; override via mock lock in test.
        return root, krec, selected, vendor_expected, pr_record, base_mdev, lock

    def test_verify_candidate_authenticates_and_guards_pr_bl31_fix(self):
        with tempfile.TemporaryDirectory() as temp:
            root, krec, selected, vendor_expected, pr_record, base_mdev, lock = (
                self._minimal_candidate_dir(Path(temp) / 'cand', static_enabled=True, include_pr_fix=True)
            )
            additions = owner.root_changes({'fes_revision': 'b' * 40}, krec, 'c' * 40, base_mdev, pr_bl31_record=pr_record)
            rootfs_tar = root / 'rootfs.tar'
            with tarfile.open(rootfs_tar, 'w') as archive:
                for path, (data, mode) in [('etc/mdev.conf', additions['etc/mdev.conf']),
                                           ('usr/share/fes/kernel-modules.json', additions['usr/share/fes/kernel-modules.json']),
                                           ('etc/fes-kernel-release', additions['etc/fes-kernel-release']),
                                           ('etc/init.d/S15fpga', additions['etc/init.d/S15fpga']),
                                           (owner.NETWORK_ID, additions[owner.NETWORK_ID])]:
                    info = tarfile.TarInfo('./' + path)
                    info.size, info.mode = len(data), mode
                    archive.addfile(info, io.BytesIO(data))
            patched_fit_sha = hashlib.sha256(b'p' * lock['stock_fit_bytes']).hexdigest()
            patched_lock = dict(lock, patched_fit_sha256=patched_fit_sha)
            (root / 'rootfs.ext4').write_bytes(b'ext4')
            (root / owner.IMAGE).write_bytes(b'img')
            boot_report_inner = {'fit_images': {'atf': {'sha256': lock['bl31_sha256']}}}
            boot_report = {'image_sha256': hashlib.sha256(b'img').hexdigest(), 'boot': boot_report_inner}
            (root / 'boot-contract.json').write_text(json.dumps(boot_report))
            files_map = {
                owner.IMAGE: {'sha256': hashlib.sha256(b'img').hexdigest(), 'size': 3},
                'rootfs.ext4': {'sha256': hashlib.sha256(b'ext4').hexdigest(), 'size': 4},
                'rootfs.tar': {'sha256': hashlib.sha256(rootfs_tar.read_bytes()).hexdigest(), 'size': rootfs_tar.stat().st_size},
                'boot-contract.json': {'sha256': hashlib.sha256((root / 'boot-contract.json').read_bytes()).hexdigest(),
                                       'size': (root / 'boot-contract.json').stat().st_size},
                'boot/vendor-boot-prefix.bin': {'sha256': hashlib.sha256(b'prefix').hexdigest(), 'size': 6},
            }
            for p in sorted((root / 'boot').rglob('*')):
                if p.is_file():
                    rel = 'boot/' + p.relative_to(root / 'boot').as_posix()
                    data = p.read_bytes()
                    files_map[rel] = {'sha256': hashlib.sha256(data).hexdigest(), 'size': len(data)}
            assembly = {name: files_map[name]['sha256'] for name in
                        (owner.IMAGE, 'rootfs.ext4', 'rootfs.tar', 'boot/vendor-boot-prefix.bin')}
            pr_summary = owner.pr_bl31_summary(
                {'classification': patched_lock['classification'],
                 'files': {'u-boot.itb': {'sha256': patched_fit_sha},
                           'stock-u-boot.itb': {'sha256': patched_lock['stock_fit_sha256']},
                           'bl31.bin': {'sha256': patched_lock['bl31_sha256']},
                           'agilex5-pr-skip-isolation.patch': {'sha256': patched_lock['patch_sha256']}}},
            )
            pr_summary['bundle_manifest_sha256'] = '9' * 64
            owner_record = {
                'format': 1, 'classification': 'de25-owner-candidate-image', 'board': 'de25-nano',
                'architecture': 'aarch64', 'fes_revision': 'c' * 40, 'kernel': krec,
                'recipe_sha256': owner.recipe_key(), 'base_image_producer': 'b' * 40,
                'base_image_receipt_sha256': 'd' * 64,
                'base_mdev_sha256': hashlib.sha256(base_mdev).hexdigest(),
                'kernel_receipt_sha256': 'e' * 64, 'derived_boot_layout': selected,
                'assembly_hashes': [assembly, assembly], 'source_date_epoch': 1,
                'normal_runtime_admission': 'closed', 'hardware_acceptance': 'not-run',
                'files': files_map, 'pr_bl31_fix': pr_summary,
            }
            (root / 'owner-image.json').write_text(json.dumps(owner_record))
            expected_files = {'/etc/mdev.conf': 'm'}
            expectation = {
                'format': 1, 'kind': 'de25-first-boot-expectation', 'boot_contract': boot_report,
                'kernel_release': owner.kernel.RELEASE, 'file_sha256': expected_files,
                'image_receipt_sha256': owner.dep.digest(root / 'owner-image.json'),
                'rootfs_tar_sha256': files_map['rootfs.tar']['sha256'],
                'whole_image_observation': 'unavailable: no installed image digest marker',
            }
            (root / 'first-boot-expectation.json').write_text(json.dumps(expectation))
            with mock.patch.object(owner.boot, 'load_lock', return_value=vendor_expected), \
                    mock.patch.object(owner.boot, 'verify_image'), \
                    mock.patch.object(owner.contract, 'inspect_boot', return_value=boot_report_inner), \
                    mock.patch.object(owner, 'verify_rootfs', return_value=expected_files), \
                    mock.patch.object(owner.firstboot, 'validate_expectation'), \
                    mock.patch.object(owner.pr_fix, 'load_lock', return_value=patched_lock):
                verified = owner.verify_candidate(root)
                self.assertEqual(verified['classification'], 'off-board candidate structural verification')

                bad_atf = {'fit_images': {'atf': {'sha256': '0' * 64}}}
                with mock.patch.object(owner.contract, 'inspect_boot', return_value=bad_atf), \
                        self.assertRaisesRegex(ValueError, 'ATF payload differs'):
                    owner.verify_candidate(root)

                without_pr = dict(owner_record)
                without_pr.pop('pr_bl31_fix')
                (root / 'owner-image.json').write_text(json.dumps(without_pr))
                with self.assertRaisesRegex(ValueError, 'changed vendor bootloader'):
                    owner.verify_candidate(root)

    def test_verify_candidate_authenticates_and_guards_boot_splash(self):
        with tempfile.TemporaryDirectory() as temp:
            root, krec, selected, vendor_expected, _, base_mdev, _ = (
                self._minimal_candidate_dir(Path(temp) / 'cand', static_enabled=False, include_pr_fix=False)
            )
            splash_bytes = b'fixture de25 splash core rbf'
            splash_sha = hashlib.sha256(splash_bytes).hexdigest()
            script_bytes = owner.boot_script.build_fit()
            script_sha = hashlib.sha256(script_bytes).hexdigest()
            (root / 'boot/boot.scr.uimg').write_bytes(script_bytes)
            (root / 'boot/splash.rbf').write_bytes(splash_bytes)
            for row in selected['boot_files']:
                if row['name'] == 'boot.scr.uimg':
                    row.update(size=len(script_bytes), sha256=script_sha)
            selected['boot_files'].append({
                'name': 'splash.rbf',
                'fat_name': owner.boot_script.SPLASH_FAT_NAME,
                'size': len(splash_bytes),
                'sha256': splash_sha,
            })
            additions = owner.root_changes({'fes_revision': 'b' * 40}, krec, 'c' * 40, base_mdev)
            rootfs_tar = root / 'rootfs.tar'
            with tarfile.open(rootfs_tar, 'w') as archive:
                for path, (data, mode) in [('etc/mdev.conf', additions['etc/mdev.conf']),
                                           ('usr/share/fes/kernel-modules.json', additions['usr/share/fes/kernel-modules.json']),
                                           ('etc/fes-kernel-release', additions['etc/fes-kernel-release']),
                                           ('etc/init.d/S15fpga', additions['etc/init.d/S15fpga']),
                                           (owner.NETWORK_ID, additions[owner.NETWORK_ID])]:
                    info = tarfile.TarInfo('./' + path)
                    info.size, info.mode = len(data), mode
                    archive.addfile(info, io.BytesIO(data))
            (root / 'rootfs.ext4').write_bytes(b'ext4')
            (root / owner.IMAGE).write_bytes(b'img')
            boot_report_inner = {'boot_script': {'boot_splash': {'enabled': True}}}
            boot_report = {'image_sha256': hashlib.sha256(b'img').hexdigest(), 'boot': boot_report_inner}
            (root / 'boot-contract.json').write_text(json.dumps(boot_report))
            files_map = {
                owner.IMAGE: {'sha256': hashlib.sha256(b'img').hexdigest(), 'size': 3},
                'rootfs.ext4': {'sha256': hashlib.sha256(b'ext4').hexdigest(), 'size': 4},
                'rootfs.tar': {'sha256': hashlib.sha256(rootfs_tar.read_bytes()).hexdigest(), 'size': rootfs_tar.stat().st_size},
                'boot-contract.json': {'sha256': hashlib.sha256((root / 'boot-contract.json').read_bytes()).hexdigest(),
                                       'size': (root / 'boot-contract.json').stat().st_size},
                'boot/vendor-boot-prefix.bin': {'sha256': hashlib.sha256(b'prefix').hexdigest(), 'size': 6},
            }
            for p in sorted((root / 'boot').rglob('*')):
                if p.is_file():
                    rel = 'boot/' + p.relative_to(root / 'boot').as_posix()
                    data = p.read_bytes()
                    files_map[rel] = {'sha256': hashlib.sha256(data).hexdigest(), 'size': len(data)}
            assembly = {name: files_map[name]['sha256'] for name in
                        (owner.IMAGE, 'rootfs.ext4', 'rootfs.tar', 'boot/vendor-boot-prefix.bin')}
            owner_record = {
                'format': 1, 'classification': 'de25-owner-candidate-image', 'board': 'de25-nano',
                'architecture': 'aarch64', 'fes_revision': 'c' * 40, 'kernel': krec,
                'recipe_sha256': owner.recipe_key(), 'base_image_producer': 'b' * 40,
                'base_image_receipt_sha256': 'd' * 64,
                'base_mdev_sha256': hashlib.sha256(base_mdev).hexdigest(),
                'kernel_receipt_sha256': 'e' * 64, 'derived_boot_layout': selected,
                'assembly_hashes': [assembly, assembly], 'source_date_epoch': 1,
                'normal_runtime_admission': 'closed', 'hardware_acceptance': 'not-run',
                'files': files_map,
                'boot_splash': {
                    'splash_rbf_sha256': splash_sha,
                    'splash_rbf_size': len(splash_bytes),
                    'boot_script_sha256': script_sha,
                },
            }
            (root / 'owner-image.json').write_text(json.dumps(owner_record))
            expected_files = {'/etc/mdev.conf': 'm'}
            expectation = {
                'format': 1, 'kind': 'de25-first-boot-expectation', 'boot_contract': boot_report,
                'kernel_release': owner.kernel.RELEASE, 'file_sha256': expected_files,
                'image_receipt_sha256': owner.dep.digest(root / 'owner-image.json'),
                'rootfs_tar_sha256': files_map['rootfs.tar']['sha256'],
                'whole_image_observation': 'unavailable: no installed image digest marker',
            }
            (root / 'first-boot-expectation.json').write_text(json.dumps(expectation))
            with mock.patch.object(owner.boot, 'load_lock', return_value=vendor_expected), \
                    mock.patch.object(owner.boot, 'verify_image'), \
                    mock.patch.object(owner.contract, 'inspect_boot', return_value=boot_report_inner), \
                    mock.patch.object(owner, 'verify_rootfs', return_value=expected_files), \
                    mock.patch.object(owner.firstboot, 'validate_expectation'):
                verified = owner.verify_candidate(root)
                self.assertEqual(verified['classification'], 'off-board candidate structural verification')

                without_splash = dict(owner_record)
                without_splash.pop('boot_splash')
                (root / 'owner-image.json').write_text(json.dumps(without_splash))
                with self.assertRaisesRegex(ValueError, 'artifact file set differs'):
                    owner.verify_candidate(root)
