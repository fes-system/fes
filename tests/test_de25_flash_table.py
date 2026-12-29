import unittest

from scripts import de25_flash_table as table


class FlashTable(unittest.TestCase):
    def setUp(self):
        self.factory = bytearray(b'\xff' * table.SIZE)
        self.factory[0:4096] = b'a' * 4096
        self.target = bytearray(self.factory)
        self.target[0:4096] = b'b' * 4096
        self.target[0x400000:0x402000] = b'c' * 8192

    def make(self, order):
        return table.make(bytes(self.factory), bytes(self.target), table.parse_order(order))

    def test_order_is_kept_and_only_changes_are_listed(self):
        manifest = self.make('0x400000-0x410000,0-0x80000')
        self.assertEqual([[row['block'] for row in part['blocks']] for part in manifest['parts']], [[1024, 1025], [0]])
        self.assertEqual(manifest['parts'][1]['blocks'][0]['factory_sha256'], table.digest(b'a' * 4096))
        text = table.header(manifest, bytes(self.target))
        self.assertEqual([(part['first'], part['end']) for part in manifest['parts']], [(1024, 1040), (0, 128)])
        # Every block has a row, in order. One that doesn't differ has the same contents twice.
        rows = [line for line in text.splitlines() if line.endswith('*/') and line.startswith('\t')]
        self.assertEqual([int(line.split()[-2]) for line in rows], list(range(4096)))
        blank = '0x' + table.digest(b'\xff' * 4096)[:2]
        self.assertEqual(text.count('{' + blank + ','), 2 * (4096 - 3) + 2)
        first = table.digest(b'b' * 4096)
        self.assertIn(','.join('0x' + first[i:i + 2] for i in range(0, 64, 2)), text)

    def test_header_last(self):
        self.target[0x2000:0x3000] = b'd' * 4096
        ranges = table.parse_order('0x400000-0x410000,0-0x80000')
        manifest = table.make(bytes(self.factory), bytes(self.target), ranges, [0])
        self.assertEqual([part['header_last'] for part in manifest['parts']], [False, True])
        self.assertEqual([row['block'] for row in manifest['parts'][1]['blocks']], [2, 0])
        text = table.header(manifest, bytes(self.target))
        self.assertEqual(text.count(', true }'), 1)
        self.assertIn(', true }, /* 0 */', text)
        with self.assertRaisesRegex(ValueError, 'names no range'):
            table.make(bytes(self.factory), bytes(self.target), ranges, [4096])

    def test_refusals(self):
        for order, message in (('0-0x1000', 'outside the given ranges'),
                               ('0-0x1000,0-0x1000,0x400000-0x402000', 'in two ranges'),
                               ('0-0x800', 'bad range'), ('0x1000-0x1000', 'bad range'),
                               ('0-0x2000000', 'bad range')):
            with self.subTest(order), self.assertRaisesRegex(ValueError, message):
                self.make(order)
        with self.assertRaisesRegex(ValueError, 'equal'):
            table.make(bytes(self.factory), bytes(self.factory), [(0, 4096)])
        with self.assertRaisesRegex(ValueError, '16 MiB'):
            table.make(b'', bytes(self.target), [(0, 4096)])


if __name__ == '__main__':
    unittest.main()
