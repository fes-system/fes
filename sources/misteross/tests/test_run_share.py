"""Runs share read-only vendor archives and fitted query trees."""
import os
from pathlib import Path
import stat
import tempfile
import unittest

from scripts.run_share import retain_vendor_archive, share_query_tree


class RunShareTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='fes-run-share-')
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.cache = self.root / 'cache'
        self.cache.mkdir()
        self._old = os.environ.get('FES_RUN_SHARE_CACHE')
        os.environ['FES_RUN_SHARE_CACHE'] = str(self.cache)
        self.addCleanup(self._restore_cache)

    def _restore_cache(self):
        if self._old is None:
            os.environ.pop('FES_RUN_SHARE_CACHE', None)
        else:
            os.environ['FES_RUN_SHARE_CACHE'] = self._old

    def test_vendor_archive_is_a_read_only_hardlink_not_a_second_copy(self):
        source = self.root / 'selected.zip'
        source.write_bytes(b'vendor-archive-bytes')
        (self.root / 'run-a').mkdir()
        (self.root / 'run-b').mkdir()
        first = retain_vendor_archive(source, self.root / 'run-a' / 'vendor.zip')
        second = retain_vendor_archive(source, self.root / 'run-b' / 'vendor.zip')
        self.assertEqual(first.read_bytes(), source.read_bytes())
        self.assertEqual(first.stat().st_ino, second.stat().st_ino)
        self.assertGreaterEqual(first.stat().st_nlink, 2)
        self.assertEqual(stat.S_IMODE(first.stat().st_mode), 0o444)
        with self.assertRaises(PermissionError):
            first.write_bytes(b'edited')
        self.assertEqual(source.read_bytes(), b'vendor-archive-bytes')
        self.assertEqual(second.read_bytes(), b'vendor-archive-bytes')

    def test_query_tree_hardlinks_the_fit_and_keeps_timequest_caches_private(self):
        fit = self.root / 'signoff'
        cache = fit / 'combined/hps/project/qdb/_compiler/golden_top/_flat/26.3.0/_all/1'
        cache.mkdir(parents=True)
        payload = fit / 'combined/hps/linux-boot.core.rbf'
        payload.write_bytes(b'fitted-rbf')
        database = fit / 'combined/hps/project/qdb/final.cdb'
        database.write_bytes(b'compiled-database')
        report_cache = cache / 'report.taw.rdb'
        report_cache.write_bytes(b'timequest-cache')
        copied = share_query_tree(fit, self.root / 'project-inputs')
        shared = copied / 'combined/hps/linux-boot.core.rbf'
        shared_db = copied / 'combined/hps/project/qdb/final.cdb'
        private = copied / report_cache.relative_to(fit)
        self.assertEqual(shared.stat().st_ino, payload.stat().st_ino)
        self.assertEqual(shared_db.stat().st_ino, database.stat().st_ino)
        self.assertNotEqual(private.stat().st_ino, report_cache.stat().st_ino)
        self.assertEqual(stat.S_IMODE(shared.stat().st_mode), 0o444)
        self.assertEqual(stat.S_IMODE(payload.stat().st_mode), 0o444)
        with self.assertRaises(PermissionError):
            shared.write_bytes(b'edited-rbf')
        private.write_bytes(b'refreshed-cache')
        self.assertEqual(report_cache.read_bytes(), b'timequest-cache')
        self.assertEqual(payload.read_bytes(), b'fitted-rbf')
        self.assertEqual(database.read_bytes(), b'compiled-database')


if __name__ == '__main__':
    unittest.main()
