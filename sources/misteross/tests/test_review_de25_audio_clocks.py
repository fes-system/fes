"""Fail-closed coverage for fitted audio observations, never timing admission."""
import csv
import io
from pathlib import Path
import tempfile
import unittest
from unittest import mock
import zipfile

from boards.de25nano.dreamcast import audio
from boards.de25nano.producers import review_audio_clocks as review


class AudioObservationTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='fes-audio-observations-')
        self.addCleanup(temporary.cleanup)
        self.directory = Path(temporary.name)
        self.clocks = [{'clock': review.MASTER, 'period_ns': '81.379',
                        'waveform': '0 40.689', 'edges': '', 'master': 'refclk'}]
        for label, period, waveform, edges in (
                ('bit_clock', '325.516', '81.379 244.137', '3 7 11'),
                ('word_clock', '20833.024', '10335.133 20751.645', '255 511 767')):
            name = 'de25_i2s_' + label
            self.clocks.extend([
                {'clock': name, 'period_ns': period, 'waveform': waveform,
                 'edges': edges, 'master': review.MASTER},
                {'clock': name + '_output', 'period_ns': period, 'waveform': waveform,
                 'edges': '', 'master': name},
            ])
        self.paths = [{'corner': corner, 'clock': clock, 'path': path, 'bound': bound,
                       'count': '1', 'delay_ns': str({'network': {'min': 2, 'max': 3},
                                                    'output': {'min': 4, 'max': 6}}[path][bound])}
                      for corner in sorted(review.CORNERS) for clock in ('bit_clock', 'word_clock')
                      for path in ('network', 'output') for bound in ('min', 'max')]

    def observe(self, **options):
        for name, rows in (('clocks.tsv', self.clocks), ('paths.tsv', self.paths)):
            stream = io.StringIO()
            writer = csv.DictWriter(stream, fieldnames=rows[0].keys(), delimiter='\t')
            writer.writeheader()
            writer.writerows(rows)
            (self.directory / name).write_text(stream.getvalue())
        return review.observations(self.directory, **options)

    def test_ds_stock_divider_has_its_own_fitted_clock(self):
        with self.assertRaises(review.BuildError):
            self.observe(nds=True)
        self.clocks[0]['clock'] = review.NDS_MASTER
        for row in (self.clocks[1], self.clocks[3]):
            row['master'] = review.NDS_MASTER
        self.assertEqual(self.observe(nds=True)['fitted_path_count'], 32)
        with self.assertRaises(review.BuildError):
            self.observe()
        self.clocks[0]['period_ns'] = '80'
        with self.assertRaises(review.BuildError):
            self.observe(nds=True)

    def test_complete_reports_keep_unmeasured_skew_out_of_the_budget(self):
        result = self.observe()
        self.assertEqual(result['fitted_path_count'], 32)
        self.assertEqual(result['fitted_corner_count'], 4)
        for row in result['conditional_pin_budgets']:
            self.assertEqual(row['setup_budget_before_unmodeled_skew_and_jitter_ns'], '157.758')
            self.assertEqual(row['hold_budget_before_unmodeled_skew_and_jitter_ns'], '157.758')
        self.assertNotIn('package_timing_admission', result)

    def test_frequency_only_or_wrongly_forwarded_clocks_are_rejected(self):
        for field, value in (('edges', '1 5 9'), ('waveform', '0 162.758'),
                             ('period_ns', '325'), ('master', 'other_clock')):
            original = self.clocks[1][field]
            self.clocks[1][field] = value
            with self.subTest(field=field), self.assertRaises(review.BuildError):
                self.observe()
            self.clocks[1][field] = original
        self.clocks[2]['master'] = review.MASTER
        with self.assertRaises(review.BuildError):
            self.observe()

    def test_master_clock_cannot_drift_to_another_rate(self):
        self.clocks[0]['period_ns'] = '80'
        with self.assertRaises(review.BuildError):
            self.observe()

    def test_missing_corner_or_duplicate_path_never_counts_as_coverage(self):
        removed = self.paths.pop()
        with self.assertRaises(review.BuildError):
            self.observe()
        self.paths.append(removed)
        self.paths.append(self.paths[0])
        with self.assertRaises(review.BuildError):
            self.observe()

    def test_invalid_path_numbers_and_counts_are_rejected(self):
        for value in ('NaN', 'Infinity', '-1', 'not-a-number'):
            self.paths[0]['delay_ns'] = value
            with self.subTest(value=value), self.assertRaises(review.BuildError):
                self.observe()
        self.paths[0]['delay_ns'] = '4'
        self.paths[0]['count'] = '0'
        with self.assertRaises(review.BuildError):
            self.observe()

    def test_inverted_min_max_is_rejected(self):
        self.paths[0]['delay_ns'] = '10'
        with self.assertRaises(review.BuildError):
            self.observe()


class AudioPllTests(unittest.TestCase):
    def test_ds_takes_only_the_made_pll_and_other_cores_only_the_vendors(self):
        temporary = tempfile.TemporaryDirectory(prefix='fes-audio-pll-')
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        pins = ''.join(f'set_location_assignment PIN_{pin} -to {port}\n'
                       f'set_instance_assignment -name IO_STANDARD "3.3-V LVCMOS" -to {port}\n'
                       for port, pin in review.PINS.items())
        vendor = '<ip xmlns:a="a">' + '<ipxact:value>A5EB013BB23BE4SR1</ipxact:value>' * 2 + '</ip>'
        archive = root / 'vendor.zip'
        with zipfile.ZipFile(archive, 'w') as package:
            package.writestr('Demonstration/FPGA/Golden_top/golden_top.qsf', pins)
            package.writestr(review.vendor_reference.PREFIX + 'golden_top.qsf', pins)
            package.writestr(review.vendor_reference.PREFIX + 'av_pll.ip', vendor)
        project = root / 'project'
        (project / 'fes_mailbox').mkdir(parents=True)
        (project / 'output_files').mkdir()
        (project / 'output_files/golden_top.pin').write_text(''.join(
            f'{port} : {pin} : output : 3.3-V LVCMOS : : 1\n' for port, pin in review.PINS.items()))
        qsf, pll = project / 'golden_top.qsf', project / 'fes_mailbox/av_pll.ip'
        qsf.write_text(pins + 'set_global_assignment -name IP_FILE fes_mailbox/av_pll.ip\n')
        made = '<ip xmlns:a="a" xmlns:b="b"><a:x/><b:y/></ip>'
        pll.write_text(made)
        with mock.patch.object(review.vendor_reference, 'ARCHIVE_SHA256', review.async_inputs.sha(archive)), \
                mock.patch.object(audio, 'PLL_SHA256', audio.pll_digest(pll)):
            self.assertIn('made_pll_sha256', review.stock_audio(project, archive, nds=True))
            # Quartus may write the namespace declarations in either order.
            pll.write_text('<ip xmlns:b="b" xmlns:a="a"><a:x/><b:y/></ip>')
            review.stock_audio(project, archive, nds=True)
            with self.assertRaisesRegex(review.BuildError, 'audio PLL differs'):
                review.stock_audio(project, archive)
            with self.assertRaisesRegex(review.BuildError, 'conflicting'):
                review.stock_audio(project, archive, machine_pll='0' * 64, nds=True)
            qsf.write_text(pins)
            with self.assertRaisesRegex(review.BuildError, 'does not select'):
                review.stock_audio(project, archive, nds=True)
            qsf.write_text(pins + 'set_global_assignment -name IP_FILE fes_mailbox/av_pll.ip\n')
            pll.write_text(vendor.replace('4SR1', '4SCS'))
            self.assertIn('derived_pll_sha256', review.stock_audio(project, archive))
            with self.assertRaisesRegex(review.BuildError, 'audio PLL differs'):
                review.stock_audio(project, archive, nds=True)
