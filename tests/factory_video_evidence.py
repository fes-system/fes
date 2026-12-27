"""Shared cases for factory video part evidence and publication.

test_factory_video_parts.py runs them for the shells fes builds itself. A core
family that declares a ``video_part`` runs them on its own producer.
"""
import copy
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
from unittest.mock import patch

if __package__:
    from .committed_misteross_fixture import make_snapshot
else:
    from committed_misteross_fixture import make_snapshot


FIXTURE = r'''
import hashlib, io, json, subprocess, sys, tarfile
from pathlib import Path
from types import SimpleNamespace
sys.path.insert(0, sys.argv[1])
from scripts import build_fes_coleco_socket_v2 as shell_producer, build_video_part as producer, video_parts, native_video_parts, native_video_clock
from scripts.export_core_package import build_identity, source_input_closure, POLICY
from scripts.functional_execution import source_roots_for_inputs
from scripts.core_package import read_package, package_identity
from scripts.cyclonev_rbf import SX120F, LoadedRbf, header_nbytes, cram_set, rbf_save, rbf_load, CramRect, classify_cram_diff, overlay_cram
root, output=Path(sys.argv[1]), Path(sys.argv[2])
def enc(value): return json.dumps(value,sort_keys=True,separators=(',',':')).encode()
def sha(value): return hashlib.sha256(value).hexdigest()
native=sys.argv[3]=='native'
REPOSITORY='https://github.com/fes-system/fes.git'
options={'native_video':True} if native else {'video_socket':True}
# What differs between shells. A family passes a Python file whose
# configure(lane, enc, sha) replaces the Coleco values with its own.
lane=SimpleNamespace(
    producer=producer, layout=native_video_parts if native else video_parts, inputs=producer.NATIVE_INPUTS if native else producer.INPUTS,
    clocks=producer.sgm, strict=native, inside=1801, outside=1799, format_version=4, shell_members=(), recipe={},
    record=lambda revision,tools,execution: shell_producer.create_build_record(root,REPOSITORY,revision,tools,execution,**options),
    manifest=lambda record,evidence,revision,tools: shell_producer.manifest(record,evidence,REPOSITORY,revision,tools,**options),
    rom_source_size=24576, rom_evidence=lambda data: {'rom_map':{'file':'rom-map.json','size':len(data),'sha256':sha(data)}},
    timing_row=lambda name,mhz: [name,mhz,mhz+10])
if sys.argv[3] not in ('raster','native'):
    configured={'root':root,'REPOSITORY':REPOSITORY}
    exec(compile(Path(sys.argv[3]).read_text(),sys.argv[3],'exec'),configured)
    configured['configure'](lane,enc,sha)
layout=lane.layout
revision=subprocess.check_output(['git','-C',str(root),'rev-parse','HEAD'],text=True).strip()
current={'inputs':source_input_closure(root,source_roots_for_inputs(lane.inputs),policy=POLICY),
         'source_roots':source_roots_for_inputs(lane.inputs),'source_closure_policy':POLICY,
         'tools':{'yosys':'synthetic validated fixture'},'execution':{'version':1,'gpu_device':0},'revision':revision,'map':layout.MAP}
record=lane.record(revision,current['tools'],current['execution'])
base=LoadedRbf(die=SX120F,header=bytes(header_nbytes(SX120F)),cram=bytearray((SX120F.cram_sx*SX120F.cram_sy+7)//8),compressed=True)
base_bytes=rbf_save(base,compressed=True)
evidence={'build_id':build_identity(record),'rbf':{'sha256':sha(base_bytes),'size':len(base_bytes)}}
mapping={'format':1,'device':'5CSEBA6U23I7','encoding':'m10k-1024x10-v1','base_sha256':sha(base_bytes),'source_size':lane.rom_source_size,'blocks':[{'bel':f'fixture-{block}','source_offset':block*1024,'word_bits':[[32*7605+(block*256+w)*40+i for i in range(40)] for w in range(256)]} for block in range(lane.rom_source_size//1024)]}
rom_map=enc(mapping)+b'\n'
evidence.update(lane.rom_evidence(rom_map))
manifest=lane.manifest(record,evidence,revision,current['tools'])
package_id=package_identity(manifest,base_bytes,rom_map,format_version=lane.format_version)
package=output/package_id; package.mkdir()
for name,value in [('manifest.toml',manifest),('core.rbf',base_bytes)]: (package/name).write_bytes(value)
shell=output/'shell'; shell.mkdir()
for name,value in [('manifest.toml',manifest),('core.rbf',base_bytes),('routed.json',b'{}'),('socket.qsf',b'fixture constraints'),('build-inputs.json',record)]: (shell/name).write_bytes(value)
(package/'rom-map.json').write_bytes(rom_map)
if 'rom-map.json' in lane.shell_members: (shell/'rom-map.json').write_bytes(rom_map)
cases={}
variants=('direct','scanlines') if len(sys.argv)>4 and sys.argv[4]=='archives' else ('direct','scanlines','outside','header','inside-legacy-column','outside-legacy-column')
frames={}
for case in variants:
    profile='scanlines' if case=='scanlines' else 'direct'
    directory=output/case; directory.mkdir()
    placed=LoadedRbf(die=SX120F,header=base.header,cram=bytearray(base.cram),compressed=True)
    cram_set(placed.cram,SX120F,3488 if 'legacy-column' in case else 1800,lane.outside if case.startswith('outside') else lane.inside,1)
    if case=='header': placed.header=bytes([1])+placed.header[1:]
    coordinate=(3488 if 'legacy-column' in case else 1800,lane.outside if case.startswith('outside') else lane.inside,case=='header')
    if coordinate not in frames:
        frames[coordinate]=rbf_save(placed,compressed=True)
    cart=frames[coordinate]
    recipe={k:current[k] for k in ('inputs','source_roots','source_closure_policy','tools','execution')}
    recipe.update(shell={name:sha((shell/name).read_bytes()) for name in ('manifest.toml','core.rbf','routed.json','socket.qsf')+lane.shell_members},variant=profile,slot_clock=layout.CLOCK,map=layout.MAP,cram_region=list(layout.CRAM),required_clocks_mhz=lane.clocks.REQUIRED_CLOCKS_MHZ,clock_constraints_sha256=sha(lane.clocks.cart_clock_constraints(root)))
    recipe.update(lane.recipe)
    part_manifest={'cart_sha256':sha(cart),'cart_size':len(cart),'device':'5CSEBA6U23I7','format':1,'map':layout.MAP,'recipe_sha256':sha(enc(recipe)),'revision':revision,'shell_build_id':build_identity(record),'shell_package_id':package_id,'shell_sha256':sha(base_bytes),'slot':layout.INTERFACE,'slot_major':1,'slot_minor':0}
    encoded=enc(part_manifest); part_id=sha(b'fes-expansion-v1\0'+encoded)
    archive=directory/'part.tar'
    with tarfile.open(archive,'w',format=tarfile.USTAR_FORMAT) as tar:
        for name,value in [('manifest.json',encoded),('cart.rbf',cart)]:
            info=tarfile.TarInfo(name);info.size=len(value);tar.addfile(info,io.BytesIO(value))
    cells={} if profile=='direct' else {'state':{'type':'MISTRAL_FF','connections':{'CLK':[4]},'port_directions':{'CLK':'input'}}}
    if native:
        cells.update(clock_input={'type':'MISTRAL_IB','connections':{'PAD':[2],'O':[3]},'port_directions':{'PAD':'input','O':'output'}},clock_buffer={'type':'MISTRAL_CLKBUF','connections':{'A':[3],'Q':[4]},'port_directions':{'A':'input','Q':'output'}})
        cells.update({f'ram{i}':{'type':'MISTRAL_M10K','parameters':{'CFG_DUAL_CLOCK':1,'CFG_MIXED_WIDTH':1},'connections':{'CLK1':[4],'CLK2':[4]},'port_directions':{'CLK1':'input','CLK2':'input'}} for i in range(48)})
    synth={'modules':{'cart':{'cells':cells,'ports':{'FPGA_CLK1_50':{'direction':'input','bits':[2]}}}}}
    (directory/'cart.json').write_bytes(enc(synth))
    if native:
        (directory/'cart-synth.json').write_bytes(enc(synth))
        clock_boundary=native_video_clock.prepare_native_clock(directory/'cart.json')
    counts=lane.producer._cell_counts(synth)
    routed={'modules':{'top':{'netnames':{layout.CLOCK:{'bits':[42]}},'cells':{}}}}
    for name,cell in cells.items():
        if cell['type'] in ('MISTRAL_FF','MISTRAL_M10K'):
            routed['modules']['top']['cells']['fes_cart$'+name]={'type':cell['type'],'connections':{pin:[42] for pin in cell['connections']}}
    checked_clocks=lane.producer.validate_clocks(routed,layout=layout)
    timing={'fmax':{name:{'constraint':freq,'achieved':freq+10} for name,freq in lane.clocks.REQUIRED_CLOCKS_MHZ.items()},'utilization':{'MISTRAL_FF':{'used':counts.get('MISTRAL_FF',0),'available':167640}}}
    if native: timing['utilization']['MISTRAL_M10K']={'used':48,'available':397}
    changes=classify_cram_diff(base,placed,CramRect(*layout.CRAM),include_outside_coordinates=True,ignore_ecc_columns=not lane.strict)
    summary={'recipe':recipe,'part_id':part_id,'manifest':part_manifest,'cram_diff':changes,'checked_clock_pins':checked_clocks,'timing':{name:lane.timing_row(name,freq) for name,freq in lane.clocks.REQUIRED_CLOCKS_MHZ.items()},'resources':timing['utilization'],'synthesis_cells':counts,'route':{'complete':True,'gpu_backend':'hip'},'cram_policy':'strict-rectangle-v1' if lane.strict else 'legacy-columns-v1','preview_matches_routed_cram':overlay_cram(base,placed,CramRect(*layout.CRAM)).cram==placed.cram}
    if native: summary['native_clock_boundary']=clock_boundary
    report={'archive_published':True,'cart_sha256':sha(cart),'cram_diff':changes,'cram_region':list(layout.CRAM),'map':layout.MAP,'part_id':part_id,'route_contract':'passed'}
    for name,value in [('cart-routed.json',routed),('timing.json',timing),('build-summary.json',summary),('cram-diff.json',report)]: (directory/name).write_bytes(enc(value))
    (directory/'route.log').write_text('Info: GPU router backend hip: fixture device ready\nInfo: Program finished normally.\n')
    cases[case]={'package':str(package),'shell':str(shell),'current':current,'profile':profile,'archive':str(archive),'directory':str(directory)}
(output/'cases.json').write_bytes(enc(cases))
'''


class ProducerEvidenceCases:
    """Exercise actual package, clock/resource and full-device CRAM readers.

    A test class sets ``video`` (the factory_video_parts module), ``core_id``
    and ``lane``: raster, native, or a file that configures a family's shell.
    """
    lane = "raster"
    core_id = "fes.coleco"

    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory()
        cls.root = Path(cls.temp.name)
        # The inspected record must name the commit containing the selected
        # source bytes even while contributor changes are uncommitted.
        cls.source = make_snapshot(cls.root / 'source-fixture')
        subprocess.run([sys.executable, "-I", "-B", "-c", FIXTURE, str(cls.source), str(cls.root), str(cls.lane)], check=True)
        cls.cases = json.loads((cls.root / "cases.json").read_bytes())
        cls.recipe = cls.video.recipes.recipe_for(cls.core_id)

        # Reuse the producer fixture above for provenance checks. Advance its
        # private repository without rebuilding any full-device RBFs, then
        # retain a real revision with changed source bytes for the rejection.
        def git(*args):
            return subprocess.check_output(["git", "-C", str(cls.source), *args], text=True).strip()
        cls.original_revision = git("rev-parse", "HEAD")
        repo = cls.source.parent.parent
        (repo / "unrelated.txt").write_text("unrelated fixture change\n")
        git("add", "--", str(repo / "unrelated.txt"))
        git("commit", "-qm", "unrelated fixture change")
        cls.later_revision = git("rev-parse", "HEAD")
        path = cls.source / "scripts/compiler_read_audit.py"
        original = path.read_bytes()
        path.write_bytes(original + b"\n# fixture source change\n")
        git("add", "--", str(path))
        git("commit", "-qm", "changed fixture source")
        cls.changed_revision = git("rev-parse", "HEAD")
        path.write_bytes(original)
        git("add", "--", str(path))
        git("commit", "-qm", "restore fixture source")
        cls.current_revision = git("rev-parse", "HEAD")
        for case in cls.cases.values():
            case["current"]["revision"] = cls.current_revision

    @classmethod
    def tearDownClass(cls):
        cls.temp.cleanup()

    def inspect(self, case, **changes):
        args = copy.deepcopy(self.cases[case])
        args.update(changes)
        return self.video._inspect(self.source, "part", args, self.recipe, {})

    def test_direct_and_scanlines_real_frame_evidence(self):
        self.assertNotEqual(self.original_revision, self.later_revision)
        self.assertNotEqual(self.original_revision, self.current_revision)
        for case in ("direct", "scanlines"):
            with self.subTest(case=case):
                value = self.inspect(case)
                self.assertEqual(value["profile"], case)
                self.assertEqual(value["revision"], self.original_revision)
                self.assertTrue(self.video.HEX64.fullmatch(value["part_id"]))

    def test_forged_and_missing_historical_revision_fail_closed(self):
        source = Path(self.cases["direct"]["archive"])
        for revision, expected in ((self.changed_revision, "differs from Git revision"),
                                   ("f" * 40, "history is unavailable")):
            with self.subTest(revision=revision):
                destination = self.root / ("revision-" + revision + ".tar")
                with tarfile.open(source, "r:") as old, tarfile.open(destination, "w", format=tarfile.USTAR_FORMAT) as new:
                    for entry in old:
                        data = old.extractfile(entry).read()
                        if entry.name == "manifest.json":
                            manifest = json.loads(data)
                            self.assertEqual(manifest["revision"], self.original_revision)
                            manifest["revision"] = revision
                            data = json.dumps(manifest, sort_keys=True, separators=(",", ":")).encode()
                        entry.size = len(data)
                        new.addfile(entry, io.BytesIO(data))
                with self.assertRaisesRegex(ValueError, expected):
                    self.inspect("direct", archive=str(destination))

    def test_sealed_part_reuse_preserves_original_tools_and_recording(self):
        current = copy.deepcopy(self.cases['direct']['current'])
        current['tools'] = {'not-installed': 'new compiler is only advisory'}
        current['execution'] = {}
        current['inputs']['scripts/export_core_package.py'] = 'f' * 64
        value = self.inspect('direct', current=current, reuse_sealed=True)
        self.assertEqual(value['profile'], 'direct')
        current['inputs']['new-design-input.v'] = 'e' * 64
        with self.assertRaisesRegex(ValueError, 'design recipe'):
            self.inspect('direct', current=current, reuse_sealed=True)

    def test_actual_outside_bit_and_header_rejected(self):
        with self.assertRaisesRegex(ValueError, "outside its CRAM"):
            self.inspect("outside")
        with self.assertRaisesRegex(ValueError, "configuration header"):
            self.inspect("header")

    def test_legacy_companion_column_policy_is_not_widened(self):
        self.inspect("outside-legacy-column")

    def test_profile_and_current_source_or_tool_mismatch_rejected(self):
        with self.assertRaisesRegex(ValueError, "current build recipe"):
            self.inspect("direct", profile="scanlines")
        for field, update in (("tools", {"yosys": "changed"}), ("inputs", {"changed.v": "f" * 64})):
            current = copy.deepcopy(self.cases["direct"]["current"])
            current[field] = update
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, "current build recipe"):
                self.inspect("direct", current=current)

    def test_evidence_snapshot_cannot_change_before_validation(self):
        with self.assertRaisesRegex(ValueError, "evidence changed after snapshot"):
            self.inspect("direct", evidence_sha256={"build-summary.json": "0" * 64})

    def test_timing_clock_and_publication_evidence_tampering(self):
        case = self.cases["scanlines"]
        directory = Path(case["directory"])
        for name, mutate, expected in (
                ("timing.json", lambda data: data["fmax"]["pixel_clk"].update(achieved=10), "timing"),
                ("cart-routed.json", lambda data: data["modules"]["top"]["cells"]["fes_cart$state"]["connections"].update(CLK=[99]), "pixel clock"),
                ("cram-diff.json", lambda data: data.update(archive_published=False), "publication evidence")):
            path = directory / name
            before = path.read_bytes()
            try:
                changed = json.loads(before)
                mutate(changed)
                path.write_bytes(self.video.canonical(changed))
                with self.subTest(name=name), self.assertRaisesRegex(ValueError, expected):
                    self.inspect("scanlines")
            finally:
                path.write_bytes(before)


class ResolverTransactionCases:
    """Check cache/publication orchestration; the real producer readers run in ProducerEvidenceCases."""
    core_id = "fes.coleco"

    def test_completed_parts_reuse_ignores_packaging_and_advisory_toolchain_drift(self):
        self.current['inputs'] = {'rtl/core.v': '1' * 64,
                                  'scripts/export_core_package.py': '2' * 64,
                                  'scripts/source_closures.json': '2' * 64,
                                  'cores/fes-coleco/toolchain.lock': '3' * 64}
        self.shell()
        self.resolve()
        self.current['tools'] = {'yosys': 'new version not required for reuse'}
        self.current['inputs']['scripts/export_core_package.py'] = '4' * 64
        self.current['inputs']['scripts/source_closures.json'] = '4' * 64
        self.current['inputs']['cores/fes-coleco/toolchain.lock'] = '5' * 64
        self.inspector.reset_mock()
        self.resolve(self.root / 'again')
        self.assertEqual(self.builder.call_count, 2)
        probes = [call.args[2] for call in self.inspector.call_args_list if call.args[1] == 'canonical']
        self.assertTrue(probes and all(args['selection_only'] for args in probes))

    def test_cached_shell_proof_cannot_be_changed_while_reusing_parts(self):
        self.shell()
        self.resolve()
        proof = self.cache.parent / 'core-video-shells' / self.package_id / 'timing.json'
        proof.chmod(0o644)
        proof.write_bytes(b'changed retained timing evidence')
        proof.chmod(0o444)
        with self.assertRaisesRegex(ValueError, 'retained shell evidence changed'):
            self.resolve(self.root / 'again')
        self.assertEqual(self.builder.call_count, 2)

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.addCleanup(self.temp.cleanup)
        self.addCleanup(lambda: self.unseal())
        self.part = self.video.recipes.recipe_for(self.core_id).video_part or {}
        self.source = self.root / "source"
        self.source.mkdir()
        self.package_id = "a" * 64
        self.package = self.root / self.package_id
        self.package.mkdir()
        self.resolved = {"directory": self.package, "inputs": {
            "selection": {"package_id": self.package_id},
            "source_selection": {"functional_inputs_sha256": "d" * 64}}}
        self.cache = self.root / "cache/core-video-parts"
        self.destination = self.root / "result"
        self.current = {"revision": "e" * 40, "tools": {"yosys": "fixture"}, "map": self.video.NATIVE_MAP}
        self.builder = patch.object(self.video, "_build_part", side_effect=self.build_part).start()
        self.addCleanup(patch.stopall)
        self.inspector = patch.object(self.video, "_inspect", side_effect=self.inspect).start()

    def unseal(self):
        for path in self.root.rglob("*"):
            if not path.is_symlink():
                path.chmod(0o755 if path.is_dir() else 0o644)

    def inspect(self, source, mode, args, recipe, env):
        if mode == "canonical":
            return copy.deepcopy(self.current)
        if mode == "shell":
            return {"package_id": self.package_id, "build_record_sha256": "1" * 64}
        archive = Path(args["archive"]).read_bytes()
        return {"profile": args["profile"], "part_id": ("b" if args["profile"] == "direct" else "c") * 64,
                "archive_sha256": hashlib.sha256(archive).hexdigest(), "archive_size": len(archive),
                "recipe_sha256": "2" * 64}

    def shell(self):
        shell = self.source / (self.part["shell_output"] if self.part else self.video.VIDEO_OUTPUTS[self.current["map"]])
        shell.mkdir(parents=True)
        for name in (*self.video.SHELL_MEMBERS, *self.part.get("shell_members", [])):
            (shell / name).write_bytes(b"fixture evidence")

    def build_part(self, source, shell, package, profile, recipe, env):
        directory = self.source / "build/video-parts" / profile
        directory.mkdir(parents=True)
        for name in self.video.PART_MEMBERS:
            (directory / name).write_bytes(b"fixture evidence")
        if self.current["map"] == self.video.NATIVE_MAP:
            (directory / "cart-synth.json").write_bytes(b"fixture synthesis evidence")
        archive = directory / "part.tar"
        archive.write_bytes(profile.encode())
        return archive

    def resolve(self, destination=None):
        return self.video.resolve_video_parts(self.source, self.resolved, destination or self.destination,
                                         cache_root=self.cache, env={}, recipe=self.video.recipes.recipe_for(self.core_id))

    def test_missing_shell_is_explicit_and_does_not_build_or_publish(self):
        with self.assertRaises(self.video.MissingVideoShell):
            self.resolve()
        self.builder.assert_not_called()
        self.assertFalse(self.destination.exists())

    def test_sealed_companion_and_parts_are_reused_without_producer_invocation(self):
        self.shell()
        result = self.resolve()
        self.assertEqual(self.builder.call_count, 2)
        self.assertEqual(self.video.read_index(result["directory"]), result["inputs"]["index"])
        result2 = self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)
        self.assertEqual(result["inputs"], result2["inputs"])
        self.assertEqual(result["index_path"].read_bytes(), result2["index_path"].read_bytes())
        self.assertEqual(len(list(self.cache.glob("*/direct/cart-synth.json"))), 1)

    def test_raster_cache_keeps_its_original_member_set(self):
        self.current["map"] = "fes.coleco-self.video.socket/1"
        self.shell()
        result = self.resolve()
        self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)
        self.assertEqual(list(self.cache.glob("*/direct/cart-synth.json")), [])
        self.assertEqual(self.video.read_index(result["directory"]), result["inputs"]["index"])

    def test_missing_sealed_native_synthesis_evidence_is_not_rebuilt(self):
        self.shell()
        self.resolve()
        evidence = next(self.cache.glob("*/direct/cart-synth.json"))
        evidence.parent.chmod(0o755)
        evidence.unlink()
        evidence.parent.chmod(0o555)
        with self.assertRaisesRegex(ValueError, "unexpected members"):
            self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)
        self.assertFalse((self.root / "second").exists())

    def test_corrupt_cached_modes_fail_before_rebuilding(self):
        self.shell()
        self.resolve()
        archive = next(self.cache.glob("*/direct/archive.tar"))
        archive.chmod(0o644)
        with self.assertRaisesRegex(ValueError, "required mode"):
            self.resolve(self.root / "second")
        self.assertEqual(self.builder.call_count, 2)
        self.assertFalse((self.root / "second").exists())

    def test_changed_final_inputs_leave_output_unpublished(self):
        self.shell()
        original = self.inspect
        calls = 0
        def changed(source, mode, args, recipe, env):
            nonlocal calls
            result = original(source, mode, args, recipe, env)
            if mode == "canonical":
                calls += 1
                if calls > 2:
                    result["tools"] = {"yosys": "changed"}
            return result
        self.inspector.side_effect = changed
        with self.assertRaisesRegex(ValueError, "inputs changed"):
            self.resolve()
        self.assertFalse(self.destination.exists())

    def test_second_profile_failure_does_not_publish_partial_index(self):
        self.shell()
        original = self.build_part
        def fail(source, shell, package, profile, recipe, env):
            if profile == "scanlines":
                raise ValueError("injected scanline failure")
            return original(source, shell, package, profile, recipe, env)
        self.builder.side_effect = fail
        with self.assertRaisesRegex(ValueError, "injected scanline"):
            self.resolve()
        self.assertFalse(self.destination.exists())
        self.assertEqual(len(list(self.cache.glob("*/direct/archive.tar"))), 1)
        self.assertEqual(len(list(self.cache.glob("*/scanlines"))), 0)
