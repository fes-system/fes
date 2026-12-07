"""Verify the fitted register, pin and clock evidence for PVR capture paths."""

import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import signoff
from boards.de25nano.scanout.video_outputs import MODELS
from scripts.fes_build_common import BuildError


class DreamcastRetainedPvrCaptureTests(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.reports = Path(root.name)
        c2 = signoff.PVR_CAPTURE_LMMODE, signoff.PVR_CAPTURE_ADDRESS
        issue = signoff.PVR_CPU_SEND, signoff.CHANNEL_OWNER
        aica = signoff.PVR_CAPTURE_PORT_BANK + '[1]', signoff.PVR_CAPTURE_AICA_MEMORY
        self.pairs = (c2, issue, aica)
        self.targets = {c2[0], issue[1], aica[0]}
        self.timing = []
        self.pins = []
        self.neighbors = {}
        self.worst_paths = []
        self.expected_links = set()
        for source, sink in self.pairs:
            for node in (source, sink):
                self.neighbors.setdefault((node, 'IN'), set())
                self.neighbors.setdefault((node, 'OUT'), set())
            self.neighbors[source, 'OUT'].add(sink)
            self.neighbors[sink, 'IN'].add(source)
            direction = signoff.PVR_CONNECTIONS[source, sink]
            target, other, peer = ((sink, '-from', source) if direction == '-to' else (source, '-to', sink))
            self.expected_links.add((target, direction, peer))
            launch, latch = signoff.pvr_connection_clocks((source, sink))
            pin = 'portawe' if (source, sink) == aica else 'd'
            for corner in sorted(MODELS):
                for kind in ('setup', 'hold'):
                    self.timing.append((corner, kind, source, sink, '0.5', launch, latch))
                    self.pins.append((corner, kind, source, sink, pin))
                    self.worst_paths.append((corner, target, direction, kind, source, sink, '0.5', launch, latch))
                    self.worst_paths.append((corner, target, other, kind, target, target, '1.0',
                                             signoff.BUS, signoff.BUS))
        machine = signoff.PVR_MACHINE
        self.neighbors[c2[0], 'IN'].add(machine + 'c2dma|lmmode[1]~DUPLICATE')
        self.neighbors[c2[1], 'IN'].update(machine + name for name in
                                          ('c2dma|destination[25]', 'c2dma|destination[21]~DUPLICATE',
                                           'c2dma|destination[22]', 'renderer.select_direct~DUPLICATE'))
        self.cones = [(node, direction, peer) for (node, direction), peers in self.neighbors.items() for peer in peers]
        self.fingerprints = {
            node: tuple(hashlib.sha256('\n'.join(sorted(self.neighbors[node, direction])).encode()).hexdigest()
                        for direction in ('IN', 'OUT'))
            for pair in self.pairs for node in pair
        }

    def write(self, name, rows):
        (self.reports / name).write_text(''.join('\t'.join(row) + '\n' for row in rows))

    def verify(self, *, pins=None, timing=None, cones=None):
        self.write('pvr-capture-pins.tsv', self.pins if pins is None else pins)
        self.write('pvr-connection-timing.tsv', self.timing if timing is None else timing)
        self.write('pvr-connection-cones.tsv', self.cones if cones is None else cones)
        with patch.object(signoff, 'PVR_CAPTURE_CONES', self.fingerprints):
            return signoff.verify_fitted_connections(self.reports, self.targets, {})[0]

    def test_exact_capture_and_related_clock_issue(self):
        links = self.verify()
        self.assertEqual(links, self.expected_links)
        self.write('pvr-tension.tsv', self.worst_paths)
        self.assertEqual(signoff.verify_pvr_tension(self.reports, self.targets, connections=links),
                         dict.fromkeys(self.targets, '0.5'))

    def test_requires_full_nonnegative_setup_and_hold_on_reviewed_clocks(self):
        row = next(item for item in self.timing if item[5] == signoff.CPU)
        for wrong in (row[:5] + (signoff.BUS, row[6]), row[:4] + ('-0.01',) + row[5:]):
            with self.subTest(wrong=wrong), self.assertRaises(BuildError):
                self.verify(timing=[wrong if item == row else item for item in self.timing])
        with self.assertRaisesRegex(BuildError, 'incomplete exact PVR connection timing'):
            self.verify(timing=self.timing[:-1])

    def test_rejects_repurposed_write_port_and_incomplete_pin_evidence(self):
        row = next(item for item in self.pins if item[-1] == 'portawe')
        with self.assertRaisesRegex(BuildError, 'unexpected exact PVR capture pin'):
            self.verify(pins=[row[:-1] + ('portadata[0]',) if item == row else item for item in self.pins])
        with self.assertRaisesRegex(BuildError, 'incomplete exact PVR capture pin timing'):
            self.verify(pins=self.pins[:-1])
        with self.assertRaisesRegex(BuildError, 'unexpected exact PVR capture pin'):
            self.verify(pins=self.pins + self.pins[:1])

    def test_rejects_changed_cone_and_requires_c2_grant_even_with_matching_hash(self):
        with self.assertRaisesRegex(BuildError, 'changed fitted PVR capture cone'):
            self.verify(cones=self.cones + [(signoff.PVR_CAPTURE_ADDRESS, 'OUT', 'new_receiver')])
        grant = (signoff.PVR_CAPTURE_ADDRESS, 'IN', signoff.PVR_MACHINE + 'renderer.select_direct~DUPLICATE')
        cones = [row for row in self.cones if row != grant]
        original = self.neighbors[grant[:2]] - {grant[2]}
        _, output = self.fingerprints[grant[0]]
        self.fingerprints[grant[0]] = hashlib.sha256('\n'.join(sorted(original)).encode()).hexdigest(), output
        with self.assertRaisesRegex(BuildError, 'missing fitted C2 layout register or direct address grant'):
            self.verify(cones=cones)
