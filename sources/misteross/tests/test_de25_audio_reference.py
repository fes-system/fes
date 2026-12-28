"""Approved audio exceptions must remain confined to their reviewed sources."""
import copy
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from boards.de25nano.scanout import audio_reference as audio, vendor_reference

ROOT = Path(__file__).resolve().parents[1]


class AudioReferenceTests(unittest.TestCase):
    def test_minimal_sources_match_tree(self):
        for name, expected in sorted(audio.MINIMAL_SOURCES.items()):
            actual = hashlib.sha256((ROOT / name).read_bytes()).hexdigest()
            with self.subTest(source=name):
                self.assertEqual(expected, actual, 'minimal whitelist differs from file bytes')

    def test_minimal_zx81_family_audio_eligibility(self):
        minimal_top = '''wire [15:0] standard_audio_sample;
        wire standard_exec_reset;
        fes_de25_audio fes_audio_inst (
          .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
          .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
          .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );
        qsys_top soc_inst (.fes_scanout_audio_sample(standard_audio_sample),
          .fes_scanout_audio_reset(standard_exec_reset));'''
        with tempfile.TemporaryDirectory(prefix='de25-min-audio-ref-') as tmp:
            root = Path(tmp)
            fit = root / 'signoff'
            project = fit / 'combined/hps/project'
            local = project / 'fes_mailbox'
            local.mkdir(parents=True)

            def reset_files():
                for name, expected in audio.MINIMAL_SOURCES.items():
                    source = ROOT / name
                    self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), expected)
                    if not name.endswith(('/min_build.py', '_hw.tcl')):
                        staged = audio.MINIMAL_STAGED_NAMES.get(name, source.name)
                        (local / staged).write_bytes(source.read_bytes())
                (project / 'golden_top.v').write_text(minimal_top)

            def write_rec(**overrides):
                params = {
                    'core_id': 'fes.zx81',
                    'programming_profile': 'de25-linux-computer-v1',
                    'standard_core': True,
                    'expansion_socket': False,
                    'minimal_scanout': True,
                    'internal_ram_kib': 16,
                    'audio_clock_reference_policy': audio.MINIMAL_POLICY,
                }
                params.update(overrides)
                rec = {'parameters': params, 'source_inputs': dict(audio.MINIMAL_SOURCES)}
                (root / 'build-inputs.json').write_text(json.dumps(rec))
                return rec

            reset_files()
            write_rec()
            self.assertEqual(audio.policy(fit), audio.MINIMAL_POLICY)
            compiled = audio.eligible(fit)
            self.assertIn('golden_top.v', compiled)
            self.assertIn('fes_mailbox/standard-clocks.sdc', compiled)

            write_rec(minimal_scanout=False)
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)
            write_rec(internal_ram_kib=1)
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)
            write_rec(audio_clock_reference_policy='de25-standard-stock-audio-clocks-v1')
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)

            rec = write_rec()
            rec['source_inputs']['boards/de25nano/zx81-hps/min_build.py'] = '0' * 64
            (root / 'build-inputs.json').write_text(json.dumps(rec))
            with self.assertRaises(audio.BuildError):
                audio.eligible(fit)

            reset_files()
            for before, after in (
                ('.fes_scanout_audio_reset(standard_exec_reset)', '.fes_scanout_audio_reset(other_reset)'),
                ('left_sample(standard_audio_sample)', 'left_sample(other_sample)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)',
                 ".fes_scanout_audio_reset(standard_exec_reset), .fes_scanout_expansion_expansion_running(1'b1)"),
            ):
                (project / 'golden_top.v').write_text(minimal_top.replace(before, after))
                with self.subTest(mutation=before), self.assertRaises(audio.BuildError):
                    audio.eligible(fit)

    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='de25-audio-reference-')
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.fit = self.root / 'signoff'
        self.project = self.fit / 'combined/hps/project'
        self.local = self.project / 'fes_mailbox'
        self.local.mkdir(parents=True)
        self.record = {'parameters': {'core_id': 'fes.zx81',
            'programming_profile': 'de25-linux-computer-v1', 'standard_core': True,
            'expansion_socket': False, 'minimal_scanout': True, 'internal_ram_kib': 16,
            'audio_clock_reference_policy': audio.MINIMAL_POLICY}, 'source_inputs': dict(audio.MINIMAL_SOURCES)}
        for name, expected in audio.MINIMAL_SOURCES.items():
            source = ROOT / name
            self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), expected)
            if not name.endswith(('/min_build.py', '_hw.tcl')):
                staged = audio.MINIMAL_STAGED_NAMES.get(name, source.name)
                (self.local / staged).write_bytes(source.read_bytes())
        # Synthetic wiring exercises policy only; it is never compiler evidence.
        self.top = '''wire [15:0] standard_audio_sample;
        wire standard_exec_reset;
        fes_de25_audio fes_audio_inst (
          .CLOCK1_50(CLOCK1_50), .source_clk(system_clk_100_internal),
          .reset_n(top_reset_n), .hold(standard_exec_reset || scanout_clock_fault),
          .left_sample(standard_audio_sample), .right_sample(standard_audio_sample), .locked(),
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );
        qsys_top soc_inst (.fes_scanout_audio_sample(standard_audio_sample),
          .fes_scanout_audio_reset(standard_exec_reset));'''
        (self.project / 'golden_top.v').write_text(self.top)
        self.write_record()

    def write_record(self):
        (self.root / 'build-inputs.json').write_text(json.dumps(self.record))

    def test_ds_clock_policy_requires_exact_stereo_wrapper_and_compiled_sources(self):
        params = dict(core_id='fes.nds', model='nds', programming_profile='de25-linux-computer-v1',
                      standard_core=True, minimal_scanout=True, expansion_socket=False,
                      hps_initialization='HPS FIRST', hdmi_output_policy=vendor_reference.POLICY,
                      machine_clock_hz=100000000, system_clock_hz=100000000, audio_clock_requested_hz=12288000,
                      audio_clock_reference_policy=audio.NDS_AUDIO_POLICY)
        derivation = 'boards/de25nano/dreamcast/audio.py'
        sources = {**audio.MACHINE_SOURCES, derivation: audio.async_inputs.sha(ROOT / derivation)}
        self.record = dict(recipe=vendor_reference.NDS_RECIPE, parameters=params, source_inputs=sources)
        self.write_record()
        top = self.project / 'golden_top.v'
        top.write_text("""wire [15:0] nds_audio_left, nds_audio_right;
            wire nds_audio_reset, nds_audio_clk, nds_audio_locked;
            av_pll fes_audio_pll (
              .refclk(CLOCK1_50), .rst(!top_reset_n), .outclk_0(nds_audio_clk), .locked(nds_audio_locked)
            );
            fes_de25_machine_audio fes_audio_inst (
              .source_clk(system_clk_100_internal), .audio_clk(nds_audio_clk), .locked(nds_audio_locked),
              .hold(nds_audio_reset), .fault(scanout_clock_fault),
              .left_sample(nds_audio_left), .right_sample(nds_audio_right),
              .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
              .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S)
            );
            qsys_top soc_inst (
                .fes_scanout_audio_left(nds_audio_left), .fes_scanout_audio_right(nds_audio_right),
                .fes_scanout_audio_reset(nds_audio_reset), .clk(clock));""")
        qsf = self.project / 'golden_top.qsf'
        pll, sdc = self.local / 'av_pll.ip', self.local / 'nds-clocks.sdc'
        pll.write_text('synthetic stock PLL')
        sdc.write_text('synthetic DS SDC')
        lines = ['IP_FILE fes_mailbox/av_pll.ip', 'SDC_FILE fes_mailbox/nds-clocks.sdc']
        for name in audio.MACHINE_SOURCES:
            (self.local / Path(name).name).write_bytes((ROOT / name).read_bytes())
            lines.append('VERILOG_FILE fes_mailbox/' + Path(name).name)
        qsf.write_text(''.join(f'set_global_assignment -name {line}\n' for line in lines))
        with mock.patch.object(audio, 'NDS_SDC', audio.async_inputs.sha(sdc)), \
                mock.patch.object(audio, 'NDS_PLL', audio.async_inputs.sha(pll)):
            self.assertEqual(audio.policy(self.fit), audio.NDS_AUDIO_POLICY)
            self.assertEqual(len(audio.eligible(self.fit)), 6)
            self.check_receipt(audio.NDS_AUDIO_POLICY)
            for path, before, after in (
                    (top, 'CLOCK1_50', 'CLOCK0_50'), (top, 'system_clk_100_internal', 'machine_clk'),
                    (top, 'av_pll fes_audio_pll', '// av_pll fes_audio_pll'),
                    (top, '.left_sample(nds_audio_left)', '.left_sample(nds_audio_right)'),
                    (top, '.hold(nds_audio_reset)', '.hold(reset)'),
                    (top, '.fes_scanout_audio_right', '.fes_scanout_audio_left'),
                    (qsf, 'av_pll.ip', 'machine_pll.ip'), (qsf, 'SDC_FILE', 'MISSING'),
                    (pll, 'stock', 'other'), (sdc, 'DS', 'different'), (self.local / 'fes_audio_i2s.v', 'module', 'other')):
                original = path.read_text()
                path.write_text(original.replace(before, after))
                with self.subTest(path=path, pin=before), self.assertRaises(audio.BuildError):
                    audio.eligible(self.fit)
                path.write_text(original)
            self.record['source_inputs']['cores/fes-common/rtl/fes_audio_i2s.v'] = '0' * 64
            self.write_record()
            with self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)

    def test_only_reviewed_standard_stock_ram_is_eligible(self):
        self.assertIn('golden_top.v', audio.eligible(self.fit))
        for key, value in (('core_id', 'fes.menu'), ('standard_core', 1),
                ('expansion_socket', True), ('internal_ram_kib', 1), ('internal_ram_kib', 2),
                ('internal_ram_kib', True), ('model', None), ('model', 'ts1000'),
                ('programming_profile', 'de25-hps-first-v1'),
                ('audio_clock_reference_policy', 'other')):
            original = copy.deepcopy(self.record)
            self.record['parameters'][key] = value
            self.write_record()
            with self.subTest(key=key), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)
            self.record = original
            self.write_record()

    def test_retired_one_model_packages_are_not_eligible(self):
        self.assertEqual(audio.fitted.STANDARD_RAM_KIB, {'fes.zx81': 16})
        for core, model, ram in (('fes.zx81', 'zx81', 1), ('fes.zx80', 'zx80', 1),
                                 ('fes.ts1000', 'ts1000', 2), ('fes.ts1500', 'ts1500', 16)):
            self.record['parameters'].update(core_id=core, model=model, internal_ram_kib=ram)
            self.write_record()
            with self.subTest(core=core), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)

    def test_machine_pll_cores_are_eligible_with_their_own_pll(self):
        wiring = '''wire [15:0] %s;
        machine_pll fes_machine_pll (
          .refclk(CLOCK1_50), .rst(!top_reset_n), .outclk_0(machine_clk), .outclk_1(machine_audio_clk),
          %%s
          .locked(machine_pll_locked) );
          fes_de25_machine_audio fes_audio_inst (
          .source_clk(machine_clk), .audio_clk(machine_audio_clk), .locked(machine_pll_locked),
          .hold(standard_exec_reset), .fault(scanout_clock_fault),
          %%s
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );'''
        mono_wiring = wiring % 'standard_audio_sample'
        stereo_wiring = wiring % 'standard_audio_left, standard_audio_right'
        mono_samples = '.left_sample(standard_audio_sample), .right_sample(standard_audio_sample),'
        stereo_samples = '.left_sample(standard_audio_left), .right_sample(standard_audio_right),'
        for core in ('fes.spectrum128', 'fes.pcxt-dos', 'fes.pc386', 'fes.pcp5', 'fes.ramtest'):
            with self.subTest(core=core):
                is_stereo = core in audio.STEREO_AUDIO_CORES
                model = {'fes.pc386': '486sx', 'fes.pcp5': 'pcp5', 'fes.ramtest': 'sdram'}.get(core, 'fixture')
                self.record['parameters'].update(core_id=core, audio_clock_reference_policy=audio.MACHINE_POLICY,
                                                 model=model)
                pll = audio.machine_pll(self.record['parameters'])
                sources = {**audio.MACHINE_SOURCES, pll[0]: pll[1]}
                self.record['source_inputs'] = dict(sources)
                if core in audio.PER_MODEL_PLLS:
                    pins = audio.PER_MODEL_PLLS[core]
                    self.record['source_inputs'][pins] = hashlib.sha256((ROOT / pins).read_bytes()).hexdigest()
                for name, expected in sources.items():
                    source = ROOT / name
                    self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), expected)
                    # The board writes every machine's PLL IP as fes_mailbox/machine_pll.ip.
                    (self.local / (audio.COMPILED_PLL if name == pll[0] else source.name)).write_bytes(source.read_bytes())
                outputs = audio.machine_pll_outputs(self.record['parameters'])
                self.top = (stereo_wiring % (outputs, stereo_samples) if is_stereo
                            else mono_wiring % (outputs, mono_samples))
                (self.project / 'golden_top.v').write_text(self.top)
                self.write_record()
                self.assertIn('golden_top.v', audio.eligible_machine(self.fit, self.record))
                # Reject mono wiring for stereo cores and stereo wiring for mono cores.
                wrong_top = (mono_wiring % (outputs, mono_samples) if is_stereo
                             else stereo_wiring % (outputs, stereo_samples))
                (self.project / 'golden_top.v').write_text(wrong_top)
                with self.assertRaises(audio.BuildError):
                    audio.eligible_machine(self.fit, self.record)
                # Another machine's PLL outputs are not this machine's wiring.
                wrong_outputs = audio.MACHINE_PLL_OUTPUTS.get('fes.pcxt-dos' if core != 'fes.pcxt-dos' else '', '')
                (self.project / 'golden_top.v').write_text(
                    (stereo_wiring % (wrong_outputs, stereo_samples) if is_stereo
                     else mono_wiring % (wrong_outputs, mono_samples)))
                with self.assertRaises(audio.BuildError):
                    audio.eligible_machine(self.fit, self.record)
                (self.project / 'golden_top.v').write_text(self.top)
                # Another machine with the same wiring has another PLL: its bytes are not this one's.
                other = 'fes.pc386' if core in ('fes.spectrum128', 'fes.ramtest') else 'fes.spectrum128'
                if audio.MACHINE_PLL_OUTPUTS.get(other, '') == audio.machine_pll_outputs(self.record['parameters']):
                    self.record['parameters']['core_id'] = other
                    self.write_record()
                    with self.assertRaises(audio.BuildError):
                        audio.eligible_machine(self.fit, self.record)
        self.record['parameters']['core_id'] = 'fes.spectrum128-other'
        self.write_record()
        with self.assertRaises(audio.BuildError):
            audio.eligible_machine(self.fit, self.record)
        # A pc386 model the per-model pins do not name has no reviewed PLL.
        self.record['parameters'].update(core_id='fes.pc386', model='486xx')
        self.write_record()
        with self.assertRaises(audio.BuildError):
            audio.eligible_machine(self.fit, self.record)

    def test_ramtest_models_pin_their_own_pll_and_outputs(self):
        """fes.ramtest's pins come from ramtest_managed/model_clocks.py. Each model pins its own PLL IP,
        whose bytes are the digest's, and its capture clock output beside the audio; a model that names
        other outputs is reviewed against them, and a model the file does not name has no reviewed PLL."""
        for model in ('sdram', 'sdram100c2', 'sdram100c3', 'sdram133c3'):
            with self.subTest(model=model):
                params = {'core_id': 'fes.ramtest', 'model': model}
                path, digest = audio.machine_pll(params)
                self.assertEqual(path, f'boards/de25nano/ramtest_managed/machine_pll_{model}.ip')
                self.assertEqual(hashlib.sha256((ROOT / path).read_bytes()).hexdigest(), digest)
                self.assertEqual(audio.machine_pll_outputs(params), '.outclk_2(machine_sdram_cap_clk),')
        params = {'core_id': 'fes.ramtest', 'model': 'sdram'}
        digest = audio.machine_pll(params)[1]
        self.assertIsNone(audio.machine_pll({'core_id': 'fes.ramtest', 'model': 'other'}))
        entry = {'pll_ip': 'machine_pll_sdram.ip', 'pll_ip_sha256': digest,
                 'pll_outputs': '.outclk_2(machine_sdram_clk_capture),'}
        with mock.patch.object(audio, 'model_clock', return_value=entry):
            self.assertEqual(audio.machine_pll_outputs(params), '.outclk_2(machine_sdram_clk_capture),')
        # pc386's models name no outputs.
        self.assertEqual(audio.machine_pll_outputs({'core_id': 'fes.pc386', 'model': '486sx'}), '')

    def test_the_amigas_are_reviewed_against_their_own_repositorys_pins(self):
        """fes-amiga brings its model_clocks.py and PLL IPs into an assembled tree. Every id reads that one
        file and is stereo, and a model that the file does not name has no reviewed PLL."""
        self.assertEqual(set(audio.AMIGA_CORES), {
            'fes.amiga', 'fes.amiga-ntsc', 'fes.amiga-500plus', 'fes.amiga-500plus-ntsc',
            'fes.amiga-600', 'fes.amiga-600-ntsc', 'fes.amiga-1200', 'fes.amiga-1200-ntsc',
            'fes.amiga-1200-030', 'fes.amiga-1200-030-ntsc', 'fes.amiga-1200-030-fpu', 'fes.amiga-1200-030-fpu-ntsc',
            'fes.amiga-cd32', 'fes.amiga-cd32-ntsc'})
        self.assertLessEqual(set(audio.AMIGA_CORES), audio.STEREO_AUDIO_CORES)
        self.assertEqual({audio.PER_MODEL_PLLS[core] for core in audio.AMIGA_CORES},
                         {'boards/de25nano/amiga/model_clocks.py'})
        with tempfile.TemporaryDirectory(prefix='de25-amiga-clocks-') as directory:
            pins = Path(directory) / 'model_clocks.py'
            pins.write_text("MODEL_CLOCKS = {'a500-pal': {'pll_ip': 'machine_pll_pal.ip', 'pll_ip_sha256': 'a' * 64},\n"
                            "    'a1200-pal': {'pll_ip': 'machine_pll_a1200_pal.ip', 'pll_ip_sha256': 'b' * 64,\n"
                            "                  'pll_outputs': '.outclk_2(machine_sdram_mem_clk),'}}\n")
            with mock.patch.dict(audio.PER_MODEL_PLLS, dict.fromkeys(audio.AMIGA_CORES, str(pins))):
                a500 = {'core_id': 'fes.amiga', 'model': 'a500-pal'}
                a1200 = {'core_id': 'fes.amiga-1200', 'model': 'a1200-pal'}
                self.assertEqual(audio.machine_pll(a500), (str(pins.with_name('machine_pll_pal.ip')), 'a' * 64))
                self.assertEqual(audio.machine_pll_outputs(a500), '')
                self.assertEqual(audio.machine_pll(a1200), (str(pins.with_name('machine_pll_a1200_pal.ip')), 'b' * 64))
                self.assertEqual(audio.machine_pll_outputs(a1200), '.outclk_2(machine_sdram_mem_clk),')
                self.assertIsNone(audio.machine_pll({'core_id': 'fes.amiga', 'model': 'a500'}))

    def test_pc386_pin_is_the_selected_models_and_a_mismatch_is_refused(self):
        """pc386's PLL pin comes from pc386/model_clocks.py for the record's model. Each counterexample
        below is constructed and must be refused: the 61.44 MHz IP compiled under the 92.16 MHz pin, the
        record pinning the 61.44 MHz IP's digest, the record holding another model_clocks.py, and a
        model_clocks.py whose pin is not the IP's bytes."""
        import subprocess
        wiring = '''wire [15:0] standard_audio_left, standard_audio_right;
        machine_pll fes_machine_pll (
          .refclk(CLOCK1_50), .rst(!top_reset_n), .outclk_0(machine_clk), .outclk_1(machine_audio_clk),
          .locked(machine_pll_locked) );
          fes_de25_machine_audio fes_audio_inst (
          .source_clk(machine_clk), .audio_clk(machine_audio_clk), .locked(machine_pll_locked),
          .hold(standard_exec_reset), .fault(scanout_clock_fault),
          .left_sample(standard_audio_left), .right_sample(standard_audio_right),
          .HDMI_MCLK(HDMI_MCLK), .HDMI_SCLK(HDMI_SCLK),
          .HDMI_LRCLK(HDMI_LRCLK), .HDMI_I2S(HDMI_I2S) );'''
        (self.project / 'golden_top.v').write_text(wiring)
        pins = audio.PER_MODEL_PLLS['fes.pc386']
        sx_ip = ROOT / 'boards/de25nano/pc386/machine_pll_486sx.ip'
        # The 61.44 MHz IP is the one this file's history replaced: output 0 back at 61.437908, nothing else.
        old_ip = sx_ip.read_bytes().replace(b'<ipxact:value>120.512821</ipxact:value>',
                                            b'<ipxact:value>61.437908</ipxact:value>', 1)
        self.assertNotEqual(old_ip, sx_ip.read_bytes())
        sha = lambda data: hashlib.sha256(data).hexdigest()

        def arrange(record_pin=None, compiled=None, pins_digest=None, pins_path=pins):
            self.record['parameters'].update(core_id='fes.pc386', model='486sx',
                                             audio_clock_reference_policy=audio.MACHINE_POLICY)
            pll = audio.machine_pll(self.record['parameters'])
            self.record['source_inputs'] = {**audio.MACHINE_SOURCES, pll[0]: record_pin or pll[1]}
            self.record['source_inputs'][pins_path] = pins_digest or sha((ROOT / pins_path).read_bytes())
            for name in audio.MACHINE_SOURCES:
                (self.local / Path(name).name).write_bytes((ROOT / name).read_bytes())
            (self.local / audio.COMPILED_PLL).write_bytes(sx_ip.read_bytes() if compiled is None else compiled)
            self.write_record()
            return pll

        pll = arrange()
        self.assertEqual(pll, ('boards/de25nano/pc386/machine_pll_486sx.ip', sha(sx_ip.read_bytes())))
        self.assertIn('fes_mailbox/' + audio.COMPILED_PLL, audio.eligible_machine(self.fit, self.record))
        for label, kwargs in (('61.44 MHz IP compiled', {'compiled': old_ip}),
                              ('record pins the 61.44 MHz IP', {'record_pin': sha(old_ip)}),
                              ('record holds another model_clocks.py', {'pins_digest': '0' * 64})):
            with self.subTest(counterexample=label):
                arrange(**kwargs)
                with self.assertRaises(audio.BuildError):
                    audio.eligible_machine(self.fit, self.record)
        # A model_clocks.py whose 486sx pin is the 61.44 MHz IP's digest (one character of the file
        # changed): the record agrees with it, but the compiled 92.16 MHz IP is not its bytes.
        with tempfile.TemporaryDirectory(prefix='de25-model-clocks-') as other:
            fake = Path(other) / 'model_clocks.py'
            fake.write_text((ROOT / pins).read_text().replace(sha(sx_ip.read_bytes()), sha(old_ip)))
            self.assertNotEqual(fake.read_bytes(), (ROOT / pins).read_bytes())
            with mock.patch.dict(audio.PER_MODEL_PLLS, {'fes.pc386': str(fake)}):
                pll = arrange(pins_path=str(fake))
                self.assertEqual(pll[1], sha(old_ip))
                with self.assertRaises(audio.BuildError):
                    audio.eligible_machine(self.fit, self.record)
                # With the 61.44 MHz IP compiled, every pin agrees, and the review admits it: the
                # counterexample above is refused for the IP's bytes alone.
                arrange(pins_path=str(fake), compiled=old_ip)
                self.assertIn('fes_mailbox/' + audio.COMPILED_PLL, audio.eligible_machine(self.fit, self.record))

    def test_source_and_compiled_serializer_changes_require_review(self):
        for name in audio.MINIMAL_SOURCES:
            original = self.record['source_inputs'][name]
            self.record['source_inputs'][name] = '0' * 64
            self.write_record()
            with self.subTest(source=name), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)
            self.record['source_inputs'][name] = original
        self.write_record()
        path = self.local / 'fes_audio_i2s.v'
        path.write_bytes(path.read_bytes() + b'// changed serializer')
        with self.assertRaises(audio.BuildError):
            audio.eligible(self.fit)

    def test_wrapper_cannot_change_clock_reset_pcm_or_expansion(self):
        for before, after in (('system_clk_100_internal', 'other_clk'),
                ('top_reset_n', 'other_reset'), ('|| scanout_clock_fault', ''),
                ('left_sample(standard_audio_sample)', 'left_sample(another_sample)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)', '.fes_scanout_audio_reset(other_reset)'),
                ('.fes_scanout_audio_reset(standard_exec_reset)',
                 ".fes_scanout_audio_reset(standard_exec_reset), .fes_scanout_expansion_expansion_running(1'b1)")):
            (self.project / 'golden_top.v').write_text(self.top.replace(before, after))
            with self.subTest(connection=before), self.assertRaises(audio.BuildError):
                audio.eligible(self.fit)

    def finding_report(self):
        return 'Status: FAIL\n; TMC-20012 - Missing output delay;\n; Port ; Reason ; Waived ;\n' + ''.join(
            '; ' + port + ' ; No output delay was set on the output port. ; ;\n'
            for port in sorted(vendor_reference.OUTPUTS | audio.PORTS))

    def test_exact32_unwaived_findings_and_unchanged_menu_policy(self):
        report = self.finding_report()
        self.assertEqual(len(audio.output_findings(report)), 32)
        self.assertEqual(len(vendor_reference.OUTPUTS), 30)
        with self.assertRaises(audio.BuildError):
            vendor_reference.output_findings(report)
        for before, after in (('HDMI_SCLK', 'other_output'),
                ('No output delay was set on the output port.', 'Another reason'),
                (' ; ;\n', ' ; Yes ;\n')):
            with self.subTest(after=after), self.assertRaises(audio.BuildError):
                audio.output_findings(report.replace(before, after, 1))
        with self.assertRaises(audio.BuildError):
            audio.output_findings(report + '; HDMI_SCLK ; No output delay was set on the output port. ; ;\n')

    def test_receipt_binding_inventory_budgets_and_receiver_cannot_drift(self):
        self.check_receipt(audio.MINIMAL_POLICY)

    def check_receipt(self, policy):
        self.record['revision'] = 'a' * 40
        self.write_record()
        review = self.root / 'review'
        reports = review / 'reports'
        reports.mkdir(parents=True)
        for name in audio.REPORTS:
            (reports / name).write_text('synthetic report: ' + name)
        tool = self.root / 'quartus_sta'
        tool.write_text('synthetic identity; never executed')
        selected = {'policy': policy, 'compiled_files_sha256': audio.eligible(self.fit),
                    'archive': '/synthetic-unused-vendor.zip'}
        (review / 'approved-reference.json').write_text(json.dumps(selected))
        output = self.project / 'output_files'
        output.mkdir()
        (output / 'golden_top.tq.drc.signoff.rpt').write_text(self.finding_report())
        observation = {'clocks': {}, 'fitted_corner_count': 4, 'fitted_path_count': 32,
            'conditional_pin_budgets': [{
                'setup_budget_before_unmodeled_skew_and_jitter_ns': '100',
                'hold_budget_before_unmodeled_skew_and_jitter_ns': '100'}]}
        # Mock physical observations here to isolate receipt binding. Actual
        # clock/path parsing has its separate malformed-report regressions.
        receipt = dict(observation, bindings={'fit': 'one'}, source_revision='a' * 40,
            stock_audio={'stock': 'one'}, vendor_hdmi_reference={'receiver': 'one'},
            command=[str(tool), '-t', str(audio.fitted.TCL.resolve()),
                     str(review / 'project-inputs/combined/hps/project'), str(reports)],
            tools_sha256={str(p): audio.async_inputs.sha(p) for p in (
                tool, audio.fitted.TCL.resolve(), Path(audio.fitted.__file__).resolve())},
            reports_sha256={p.name: audio.async_inputs.sha(p) for p in reports.iterdir()})
        if policy == audio.NDS_AUDIO_POLICY:
            receipt['command'].append(audio.fitted.NDS_MASTER)

        def verify(candidate):
            (review / 'receipt.json').write_text(json.dumps(candidate))
            return audio.verify(self.fit, review)
        with mock.patch.object(audio.async_inputs, 'bindings', return_value={'fit': 'one'}), \
                mock.patch.object(audio.fitted, 'observations', return_value=observation), \
                mock.patch.object(audio.fitted, 'stock_audio', return_value={'stock': 'one'}), \
                mock.patch.object(audio.vendor_reference, 'verify', return_value={'receiver': 'one'}):
            self.assertEqual(verify(receipt)['fitted_path_count'], 32)
            if policy == audio.NDS_AUDIO_POLICY:
                for extra in ([], [audio.fitted.MASTER], [audio.fitted.MACHINE_MASTER]):
                    with self.assertRaises(audio.BuildError):
                        verify({**receipt, 'command': receipt['command'][:-1] + extra})
            for field, value in (('bindings', {'fit': 'other'}), ('source_revision', 'b' * 40),
                    ('tools_sha256', {}), ('reports_sha256', {}),
                    ('stock_audio', {'stock': 'other'}),
                    ('vendor_hdmi_reference', {'receiver': 'other'}),
                    ('command', [str(tool), '-t', '/other.tcl', 'project', 'reports'])):
                changed = copy.deepcopy(receipt)
                changed[field] = value
                with self.subTest(field=field), self.assertRaises(audio.BuildError):
                    verify(changed)
            for value in ('0', '-1', 'NaN'):
                observation['conditional_pin_budgets'][0][
                    'setup_budget_before_unmodeled_skew_and_jitter_ns'] = value
                with self.subTest(budget=value), self.assertRaises(audio.BuildError):
                    verify(dict(receipt, conditional_pin_budgets=observation['conditional_pin_budgets']))
