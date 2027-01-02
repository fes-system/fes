"""The DE25 pc386's audio clock pins come from its own per-model machine clocks."""
import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from boards.de25nano.scanout import audio_reference as audio
from tests.test_de25_audio_reference import ROOT, AudioReviewFixture


class Pc386AudioReferenceTests(AudioReviewFixture):
    def test_the_pcs_are_eligible_with_their_own_pll(self):
        self.check_machine_pll_cores({'fes.spectrum128': 'fixture', 'fes.pcxt-dos': 'fixture',
                                      'fes.pc386': '486sx', 'fes.pcp5': 'pcp5', 'fes.ramtest': 'sdram'})
        # The 386's models name no outputs.
        self.assertEqual(audio.machine_pll_outputs({'core_id': 'fes.pc386', 'model': '486sx'}), '')

    def test_pc386_pin_is_the_selected_models_and_a_mismatch_is_refused(self):
        """pc386's PLL pin comes from pc386/model_clocks.py for the record's model. Each counterexample
        below is constructed and must be refused: the 61.44 MHz IP compiled under the 92.16 MHz pin, the
        record pinning the 61.44 MHz IP's digest, the record holding another model_clocks.py, and a
        model_clocks.py whose pin is not the IP's bytes."""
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


if __name__ == '__main__':
    unittest.main()
