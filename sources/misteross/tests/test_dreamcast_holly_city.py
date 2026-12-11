from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import build, holly_city, holly_gouraud, holly_reciprocal


class HollyCityTest(unittest.TestCase):
    def test_exact_sampler_and_authored_inputs(self):
        rtl = build.RTL / "holly"
        stock = (rtl / build.HOLLY_SAMPLER_RTL).read_bytes()
        prior = holly_gouraud.derive(holly_reciprocal.derive(stock))
        self.assertEqual(sha256(holly_city.derive_sampler(prior)).hexdigest(), holly_city.SAMPLER_SHA256)
        with TemporaryDirectory() as work:
            directory = Path(work)
            holly_city.stage_assets(directory, rtl)
            files = {str(p.relative_to(directory)) for p in directory.rglob("*") if p.is_file()}
            self.assertEqual(files, {*holly_city.RTL, *holly_city.IP_INPUTS, holly_city.VIEWPORT})
            bad = (holly_city.HERE / holly_city.SAMPLER_PATCH).read_bytes() + b"\n"
            (directory / holly_city.SAMPLER_PATCH).write_bytes(bad)
            with patch.object(holly_city, "HERE", directory):
                with self.assertRaisesRegex(ValueError, "City sampler patch"):
                    holly_city.derive_sampler(prior)

    def test_wet_row_beat_wrapper(self):
        with TemporaryDirectory() as work:
            directory = Path(work)
            build.prepare_system(directory, build.GDROM_RTC, board_loader=True, board_gdrom=True,
                                 menu_controller=True, hps_boot=True, native_aica=True, aica_sdram=True,
                                 aica_audio=True, aica_wet_dsp=True, aica_wave_service=True)
            wrapper = (directory / holly_city.SYSTEM_RTL).read_bytes()
            self.assertEqual(sha256(wrapper).hexdigest(), holly_city.SYSTEM_SHA256)
            for port in (b"framebuffer_read", b"framebuffer_read_beat", b"framebuffer_row_beat"):
                self.assertEqual(wrapper.count(b"." + port + b"(" + port + b")"), 2)

    def test_depth_selector_survives_managed_qsf_merge(self):
        macro = holly_city.DEPTH_MACRO
        self.assertEqual(holly_city.depth_assignments(macro, "", selected=True), [macro])
        self.assertEqual(holly_city.depth_assignments("", "", selected=False), [])
        for local, shell, selected in ((macro, "", False), ("", "", True), (macro, macro, True),
                                       (macro + "\n" + macro, "", True), (macro[:-1] + "0", "", True)):
            with self.assertRaisesRegex(ValueError, "FP32 depth selector"):
                holly_city.depth_assignments(local, shell, selected=selected)

    def test_ta_reset_preservation_is_one_exact_assignment_pair(self):
        qsf = "\n".join(holly_city.TA_RESET_ASSIGNMENTS)
        holly_city.verify_reset_assignments(qsf, selected=True)
        holly_city.verify_reset_assignments("", selected=False)
        for changed in ("", qsf + "\n" + qsf, qsf.replace("PRESERVE_REGISTER", "PRESERVE_GENERIC")):
            with self.assertRaisesRegex(ValueError, "TA RESET"):
                holly_city.verify_reset_assignments(changed, selected=True)


if __name__ == "__main__":
    unittest.main()
