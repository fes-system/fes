"""Runs share read-only vendor archives and fitted query trees."""
import os
from pathlib import Path
import stat
import tempfile
import unittest
from unittest import mock

from scripts import run_share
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

    def test_query_tree_keeps_eda_diagnostics_private_and_writable(self):
        fit = self.root / 'signoff'
        legacy = fit / 'combined/hps/project/qdb/_compiler/golden_top/_flat/26.3.0/legacy/1'
        legacy.mkdir(parents=True)
        runlog = legacy / 'runlog.db'
        runlog.write_bytes(b'fitted-runlog')
        messages = legacy / 'golden_top.eda.qmsgdb'
        messages.write_bytes(b'fitted-qmsgdb')
        routing = fit / 'combined/hps/project/qdb/_compiler/golden_top/_flat/26.3.0/final/1/routing.qdb'
        routing.parent.mkdir(parents=True)
        routing.write_bytes(b'fitted-routing')
        copied = share_query_tree(fit, self.root / 'eda-inputs')
        private_log = copied / runlog.relative_to(fit)
        private_msg = copied / messages.relative_to(fit)
        shared_route = copied / routing.relative_to(fit)
        self.assertNotEqual(private_log.stat().st_ino, runlog.stat().st_ino)
        self.assertNotEqual(private_msg.stat().st_ino, messages.stat().st_ino)
        self.assertEqual(shared_route.stat().st_ino, routing.stat().st_ino)
        self.assertTrue(private_log.stat().st_mode & 0o200)
        self.assertTrue(private_msg.stat().st_mode & 0o200)
        private_log.write_bytes(b'eda-updated-runlog')
        private_msg.write_bytes(b'eda-updated-qmsgdb')
        self.assertEqual(runlog.read_bytes(), b'fitted-runlog')
        self.assertEqual(messages.read_bytes(), b'fitted-qmsgdb')
        with self.assertRaises(PermissionError):
            shared_route.write_bytes(b'edited-routing')

    def test_fallback_vendor_cache_is_host_level_and_shared_across_runs(self):
        for name in ('FES_RUN_SHARE_CACHE', 'FES_TOOLCHAIN_CACHE_ROOT', 'CACHE_ROOT'):
            previous = os.environ.pop(name, None)
            self.addCleanup(lambda key=name, value=previous: os.environ.__setitem__(key, value)
                            if value is not None else os.environ.pop(key, None))
        host = self.root / 'host-home'
        host.mkdir()
        previous_home = os.environ.get('HOME')
        previous_xdg = os.environ.get('XDG_CACHE_HOME')
        os.environ['HOME'] = str(host)
        os.environ['XDG_CACHE_HOME'] = str(host / '.cache')
        self.addCleanup(lambda: os.environ.__setitem__('HOME', previous_home)
                        if previous_home is not None else os.environ.pop('HOME', None))
        self.addCleanup(lambda: os.environ.__setitem__('XDG_CACHE_HOME', previous_xdg)
                        if previous_xdg is not None else os.environ.pop('XDG_CACHE_HOME', None))
        missing_host_cache = host / 'no-quartus-tree' / 'share-cache'
        source = self.root / 'selected.zip'
        source.write_bytes(b'vendor-archive-bytes')
        (self.root / 'run-a').mkdir()
        (self.root / 'run-b').mkdir()
        with mock.patch.object(run_share, 'HOST_RUN_CACHE', missing_host_cache):
            first = retain_vendor_archive(source, self.root / 'run-a' / 'vendor.zip')
            second = retain_vendor_archive(source, self.root / 'run-b' / 'vendor.zip')
        self.assertEqual(first.stat().st_ino, second.stat().st_ino)
        self.assertFalse((self.root / 'run-a' / '.fes-run-share').exists())
        self.assertFalse((self.root / 'run-b' / '.fes-run-share').exists())
        cached = list((host / '.cache' / 'fes' / 'run-share' / 'vendor').glob('*/vendor.zip'))
        self.assertEqual(len(cached), 1)
        self.assertEqual(cached[0].stat().st_ino, first.stat().st_ino)
        self.assertFalse(cached[0].is_relative_to(self.root / 'run-a'))
        self.assertFalse(cached[0].is_relative_to(self.root / 'run-b'))


if __name__ == '__main__':
    unittest.main()
