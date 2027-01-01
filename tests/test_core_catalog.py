import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import shutil
import tomllib
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))
import core_catalog
import core_dev_accept
import factory_video_parts
from tests.factory_video_evidence import fixture_recipe

class CatalogTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.metadata = self.root / 'metadata.toml'
        self.metadata.write_text('version = 1\nsource_id = "fes-first-party"\n[[cores]]\ncore_id = "fes.pong"\nlabel = "Pong"\nsystem = "pong"\nstanding = "supported"\n')

    def candidate(self, *, video_interface=None, source_bound=False, parts=False, native=None):
        folder = self.root / 'candidate'; folder.mkdir()
        fixtures = ROOT / 'sources/FogCast/corepackage/testdata'
        fixture = fixtures / 'core-bundle-v2'
        manifest = (fixture / 'manifests/valid-basic.toml').read_bytes().replace(b'fes.fixture', b'fes.pong')
        core = 'fes.atari-st' if video_interface else 'fes.pong'
        if native:
            core = 'fes.zx81'
            manifest = manifest.replace(b'fes.pong', core.encode())
            manifest = manifest.replace(b'https://example.invalid/fes-pong', native['repo'].encode())
        if video_interface:
            # The Atari ST has video parts and lives in its own repository.
            recipes = core_catalog.recipes
            registered = patch.dict(recipes.FORMAT2_RECIPES, {core: fixture_recipe(recipes)})
            registered.start()
            self.addCleanup(registered.stop)
            fixture = fixtures / 'core-bundle-v3'
            manifest = (fixture / 'manifests/valid-basic.toml').read_bytes()
            fixture_id = tomllib.loads(manifest.decode())['core']['id'].encode()
            manifest = manifest.replace(b'id = "' + fixture_id + b'"', b'id = "fes.atari-st"', 1)
            manifest = manifest.replace(b'id = "fes.simple-game"', b'id = "fes.computer"')
            manifest += b'\n[[interfaces]]\nid = "fes.expansion.atari-st-bus"\nmajor = 1\nminor = 0\nrequired = false\n'
            shutil.copyfile(fixture / 'maps/valid-basic.json', folder / 'rom-map.json')
            manifest += f'\n[[interfaces]]\nid = "{video_interface}"\nmajor = 1\nminor = 0\nrequired = false\n'.encode()
            self.metadata.write_text(self.metadata.read_text().replace('fes.pong', core))
        payload = (fixture / 'payloads/fes-fixture.rbf').read_bytes()
        (folder / 'manifest.toml').write_bytes(manifest)
        (folder / 'core.rbf').write_bytes(payload)
        program = '''import sys,json,hashlib
from pathlib import Path
sys.path.insert(0, sys.argv[1])
from scripts.export_core_package import _archive_bytes
from scripts.core_package import read_package
p=Path(sys.argv[2]);p.joinpath('core.fcore').write_bytes(_archive_bytes(p.joinpath('manifest.toml').read_bytes(),p.joinpath('core.rbf').read_bytes(),(p/'rom-map.json').read_bytes() if (p/'rom-map.json').exists() else None))
x=read_package(p/'core.fcore');print(json.dumps({'package_id':x.package_id,'core_id':x.fields['core']['id']}))'''
        identity = json.loads(subprocess.check_output([sys.executable,'-I','-c',program,str(ROOT/'sources/misteross'),str(folder)],text=True))
        sha = lambda b: hashlib.sha256(b).hexdigest()
        selection = ('format = 2\nkind = "core-package"\ncore_id = "'+core+'"\npackage_id = "'+identity['package_id']+'"\nmisteross_revision = "'+'1'*40+'"\nmister_packages_revision = "'+'1'*40+'"\npayload_sha256 = "'+sha(payload)+'"\n').encode()
        (folder/'selection.toml').write_bytes(selection)
        archive = (folder/'core.fcore').read_bytes()
        receipt = {'format':1,'core_id':core,'package_id':identity['package_id'],'archive':{'path':'core.fcore','sha256':sha(archive),'size':len(archive)},'sources':{n:'1'*40 for n in ['FogCast','libmister-runtime','misteross','mister-packages']},'selection':{'path':'selection.toml','sha256':sha(selection),'manifest_sha256':sha(manifest),'payload_sha256':sha(payload)}}
        if source_bound:
            sidecar = dict(format=1, selected_repository='https://example.com/fes.git', selected_revision='1'*40,
                           selected_source_path='sources/misteross', original_repository='https://example.com/fes.git',
                           original_revision='1'*40, original_source_path='sources/misteross',
                           functional_inputs_sha256='2'*64, original_record_sha256='3'*64, selected_record_sha256='3'*64,
                           package_id=identity['package_id'], core_rbf_sha256=sha(payload))
            if native:
                sidecar.update(selected_repository=native['repo'], original_repository=native['repo'])
            encoded = json.dumps(sidecar).encode()
            (folder/'selection.provenance.json').write_bytes(encoded)
            receipt.update(format=2, source_selection=dict(path='selection.provenance.json', sha256=sha(encoded)))
        if parts:
            records, files = [], {}
            for profile in factory_video_parts.PROFILES:
                archive = (profile + ' synthetic publication fixture').encode()
                part_id = sha(archive)
                relative = identity['package_id'] + '/' + part_id + '.tar'
                files[relative] = archive
                records.append(dict(profile=profile, part_id=part_id, archive_path=relative,
                                    archive_sha256=sha(archive), archive_size=len(archive)))
            index = factory_video_parts.canonical(dict(version=1, packages=[dict(package_id=identity['package_id'], parts=records)]))
            factory_video_parts._publish(folder/'core-video-parts', files | {'index.json': index})
            self.addCleanup(lambda: factory_video_parts._remove(folder/'core-video-parts'))
            (folder/'fes-core-video-parts.json').write_bytes(index)
            receipt['video_parts'] = dict(path='fes-core-video-parts.json', sha256=sha(index), size=len(index))
        path = folder/'prepared.json'; path.write_text(json.dumps(receipt));return path

    def test_development_release_uses_qualified_zx81_without_an_in_tree_recipe(self):
        pin = dict(repo='https://github.com/fes-system/fes-zx81', commit='2'*40,
                   assembled='1'*40, fes_ref='3'*40)
        candidate = self.candidate(source_bound=True, native=pin)
        proof = candidate.with_name('qualification.json')

        def publish(native):
            proof.write_text(json.dumps({'request': {'native': native}}))
            return core_catalog.publish_release(ROOT, {'fes.zx81': candidate},
                                                self.root/'out', board='de10-nano')

        with self.assertRaisesRegex(ValueError, 'qualified native pin'):
            publish(None)
        with self.assertRaisesRegex(ValueError, 'native pin'):
            publish(dict(pin, assembled='4'*40))
        self.assertFalse((self.root/'out').exists())
        entry, = publish(pin)['entries']
        self.assertEqual(entry['core_id'], 'fes.zx81')
        self.assertEqual((self.root/'out'/entry['archive_path']).read_bytes(),
                         candidate.with_name('core.fcore').read_bytes())

    def test_unprepared_core_has_no_install_action(self):
        value = core_catalog.publish(ROOT,self.metadata,{},self.root/'out')
        self.assertEqual(value['source_id'],'fes-first-party')
        self.assertNotIn('package_id',value['entries'][0])

    def test_publish_binds_prepared_identity(self):
        candidate = self.candidate()
        value = core_catalog.publish(ROOT,self.metadata,{'fes.pong':candidate},self.root/'out')
        row=value['entries'][0]
        self.assertEqual(row['package_id'],json.loads(candidate.read_text())['package_id'])
        self.assertEqual(hashlib.sha256((self.root/'out'/row['archive_path']).read_bytes()).hexdigest(),row['archive_sha256'])

    def test_repeat_publication_same_bytes(self):
        candidate=self.candidate()
        a=core_catalog.publish(ROOT,self.metadata,{'fes.pong':candidate},self.root/'a')
        b=core_catalog.publish(ROOT,self.metadata,{'fes.pong':candidate},self.root/'b')
        self.assertEqual(a,b)

    def test_raster_shell_requires_companions_in_preparation_and_catalog(self):
        candidate = self.candidate(video_interface='fes.fabric.video.raster-rgb888', source_bound=True)
        with self.assertRaisesRegex(ValueError, 'requires its selected parts inventory'):
            core_dev_accept.candidate_arguments(candidate)
        with self.assertRaisesRegex(ValueError, 'requires its selected parts inventory'):
            core_catalog.publish(ROOT, self.metadata, {'fes.atari-st': candidate}, self.root/'out')
        self.assertFalse((self.root/'out').exists())
        # A historical v1 receipt must not bypass the publication guard either.
        receipt = json.loads(candidate.read_bytes())
        receipt['format'] = 1
        receipt.pop('source_selection')
        candidate.write_text(json.dumps(receipt))
        with self.assertRaisesRegex(ValueError, 'publication requires its selected parts inventory'):
            core_catalog.publish(ROOT, self.metadata, {'fes.atari-st': candidate}, self.root/'out')

    def test_raster_catalog_keeps_exact_shell_companions(self):
        candidate = self.candidate(video_interface='fes.fabric.video.raster-rgb888', source_bound=True, parts=True)
        value = core_catalog.publish(ROOT, self.metadata, {'fes.atari-st': candidate}, self.root/'out')
        entry = value['entries'][0]
        self.assertEqual([part['profile'] for part in entry['video_parts']], ['direct', 'scanlines'])
        for part in entry['video_parts']:
            published = self.root/'out'/part['archive_path']
            self.assertEqual(part['archive_path'].split('/')[1], entry['package_id'])
            self.assertEqual(hashlib.sha256(published.read_bytes()).hexdigest(), part['archive_sha256'])

    def test_raster_catalog_rejects_changed_companion_before_publication(self):
        candidate = self.candidate(video_interface='fes.fabric.video.raster-rgb888', source_bound=True, parts=True)
        archive = next((candidate.parent/'core-video-parts').glob('*/*.tar'))
        archive.chmod(0o644)
        archive.write_bytes(b'changed')
        archive.chmod(0o444)
        with self.assertRaisesRegex(ValueError, 'digest or size differs'):
            core_catalog.publish(ROOT, self.metadata, {'fes.atari-st': candidate}, self.root/'out')
        self.assertFalse((self.root/'out').exists())

    def test_tampered_or_wrong_core_candidate_rejected(self):
        candidate=self.candidate();candidate.with_name('core.fcore').write_bytes(b'changed')
        with self.assertRaises(ValueError):core_catalog.publish(ROOT,self.metadata,{'fes.pong':candidate},self.root/'out')
        self.assertFalse((self.root/'out').exists())

    def test_wrong_core_candidate_rejected(self):
        candidate = self.candidate()
        self.metadata.write_text(self.metadata.read_text().replace('fes.pong', 'fes.ramtest'))
        with self.assertRaises(ValueError):
            core_catalog.publish(ROOT, self.metadata, {'fes.ramtest': candidate}, self.root / 'out')
        self.assertFalse((self.root / 'out').exists())

    def test_curated_metadata_covers_offered_registered_cores(self):
        value = core_catalog.publish(ROOT, ROOT / 'config/core-library.toml', {}, self.root / 'all')
        rows = {row['core_id']: row for row in value['entries']}
        recipes = set(core_catalog.recipes.load_recipes())
        self.assertTrue(set(rows) <= recipes)
        self.assertNotIn('fes.menu', rows)
        self.assertNotIn('fes.pcxt', rows)
        self.assertEqual(rows['fes.ramtest']['standing'], 'supported')
        self.assertEqual(rows['fes.ramtest']['system'], 'ramtest')
        self.assertEqual(rows['fes.pcxt-dos']['system'], 'pcxt')
        self.assertEqual(rows['fes.pcxt-dos']['standing'], 'experimental')
        self.assertTrue(all('package_id' not in row for row in rows.values()))

    def test_first_party_catalog_rejects_unlisted_candidates(self):
        for core_id in ('fes.menu', 'fes.pcxt'):
            with self.subTest(core_id=core_id):
                output = self.root / core_id
                with self.assertRaisesRegex(ValueError, 'candidate core is not in catalog'):
                    core_catalog.publish(ROOT, ROOT / 'config/core-library.toml',
                                         {core_id: self.root / 'prepared.json'}, output)
                self.assertFalse(output.exists())

    def test_idle_menu_cannot_be_published_as_a_playable_core(self):
        self.metadata.write_text(self.metadata.read_text().replace('fes.pong', 'fes.menu'))
        with self.assertRaisesRegex(ValueError, 'not a playable catalog core'):
            core_catalog.publish(ROOT, self.metadata, {}, self.root / 'out')

    def test_output_collision_preserves_existing_catalog(self):
        output=self.root/'out';output.mkdir();(output/'catalog.json').write_text('retained')
        with self.assertRaises(FileExistsError):core_catalog.publish(ROOT,self.metadata,{},output)
        self.assertEqual((output/'catalog.json').read_text(),'retained')

if __name__ == '__main__':unittest.main()
