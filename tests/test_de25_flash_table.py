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
        self.assertEqual([row['block'] for row in manifest['blocks']], [1024, 1025, 0])
        self.assertEqual(manifest['blocks'][2]['factory_sha256'], table.digest(b'a' * 4096))
        text = table.header(manifest, bytes(self.target))
        self.assertLess(text.index('{ 0, '), text.index('{ 1024, '))
        first = table.digest(b'b' * 4096)
        self.assertIn(','.join('0x' + first[i:i + 2] for i in range(0, 64, 2)), text)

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
