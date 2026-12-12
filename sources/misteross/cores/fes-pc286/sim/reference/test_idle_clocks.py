# SPDX-License-Identifier: MIT
"""Offline tests of the raw-pin diagnostic, independent of the CPU replay."""
import unittest

from idle_clocks import mismatches, pin_break


def sample(address, status, phase):
    return (0, address, 0, 0, 0, 0, 0, status, phase, 0, 0)


def fetches():
    return [s for addr in range(0, 8, 2)
            for s in (sample(addr, 13, 1), sample(addr + 2, 15, 2))]


class LeadTests(unittest.TestCase):
    def test_address_and_status(self):
        prefix = fetches()
        prefix[-1] = sample(0xffffff, 15, 2)
        self.assertEqual(pin_break(prefix + [sample(0, 9, 1)]), (8, True, True))
        # A trace without an initial address lead is outside this test.
        prefix[1] = sample(0, 15, 2)
        self.assertIsNone(pin_break(prefix + [sample(0, 9, 1)]))

    def test_status_only_after_port_write(self):
        prefix = fetches()
        prefix[-1] = sample(0, 11, 2)
        prefix += [sample(0, 10, 1), sample(0xc00007, 11, 2)]
        self.assertEqual(pin_break(prefix + [sample(0xc00007, 4, 1)]), (10, True, False))

    def test_address_only_after_memory_write(self):
        prefix = fetches()
        prefix[-1] = sample(0x20, 7, 2)
        tail = [sample(0xffffff, 7, 2), sample(2, 4, 1)]
        self.assertEqual(pin_break(prefix + [sample(0x20, 6, 1)] + tail), (10, False, True))
        self.assertIsNone(pin_break(prefix + [sample(0x20, 5, 1)] + tail))

    def test_write_data_error_retains_the_earlier_idle(self):
        digest = 'a' * 40
        log = (f'also extra Ti before Ts {digest} (case 1) T=8\n'
               f'opcode e7 {digest} (case 1) T=9: active write-data lane\n'
               'PC286 native: 0/1 silicon captures match, 1 differences\n')
        idle, other, compound = mismatches(log, 1)
        self.assertEqual(idle, {})
        self.assertEqual(list(other), [digest])
        self.assertEqual(compound, {digest: 8})
        with self.assertRaises(ValueError):
            mismatches(log.replace('active write-data lane', 'one extra Ti before Ts, remainder matched'), 1)


if __name__ == '__main__':
    unittest.main()
