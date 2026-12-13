import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('service_logs', Path(__file__).parents[1] / 'collect_service_logs.py')
logs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(logs)


class ArchiveTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / 'archive'
        self.now = 1_800_000_000
        self.stamp = '2027-01-15T08:00:00.000000000Z'

    def archive(self):
        return logs.Archive(self.root, max_bytes=1_000_000, segment_bytes=160_000, clock=lambda: self.now)

    def test_shared_budget_removes_oldest_segments_and_keeps_cursor(self):
        archive = self.archive()
        for i in range(18):
            archive.append(logs.SERVICES[i % 4], 'a' * 64, self.stamp, 'x' * 100_000, i + 1)
        self.assertLessEqual(sum(p.stat().st_size for p in self.root.iterdir()), 1_000_000)
        self.assertLess(len(archive.files()), 18)
        restored = self.archive()
        self.assertEqual(restored.cursors['server']['count'], 18)

    def test_age_expiry_and_idle_pruning_leave_unrelated_files(self):
        archive = self.archive()
        archive.append('https', 'a' * 64, self.stamp, 'fixture', 1)
        for _, p, _ in archive.files():
            os.utime(p, (self.now, self.now))
        other = self.root / 'unrelated.txt'
        other.write_text('keep')
        self.now += 8 * 86400
        archive.prune()
        self.assertEqual(archive.files(), [])
        self.assertEqual(other.read_text(), 'keep')
        archive.append('https', 'a' * 64, self.stamp, 'expired replay', 2)
        self.assertEqual(archive.files(), [])

    def test_queries_credentials_and_bodies_not_added(self):
        archive = self.archive()
        message = 'GET /reset?token=sample-password HTTP/1.1 Authorization: Bearer sample-access Cookie=session-secret'
        archive.append('https', 'a' * 64, self.stamp, message, 1)
        raw = archive.files()[0][1].read_text()
        for secret in ('sample-password', 'sample-access', 'session-secret'):
            self.assertNotIn(secret, raw)
        self.assertEqual(json.loads(raw)['service'], 'https')

    def test_restart_replay_is_deduplicated_and_new_container_is_retained(self):
        archive = self.archive()
        for ordinal in (1, 2):
            archive.append('https', 'a' * 64, self.stamp, f'original {ordinal}', ordinal)
        restored = self.archive()
        for ordinal in (1, 2, 3):
            restored.append('https', 'a' * 64, self.stamp, f'replayed {ordinal}', ordinal)
        restored.append('https', 'b' * 64, self.stamp, 'replacement', 1)
        records = [json.loads(line) for _, p, _ in restored.files() for line in p.read_text().splitlines()]
        self.assertEqual(len(records), 4)
        self.assertEqual(sum(row['record'] == 'replayed 3' for row in records), 1)
        self.assertEqual(sum(row['record'] == 'replacement' for row in records), 1)

    def test_linked_archive_entries_are_rejected(self):
        archive = self.archive()
        target = Path(self.temp.name) / 'outside'
        target.write_text('untouched')
        link = self.root / 'https-20270115T080000-1.jsonl'
        try:
            link.symlink_to(target)
        except OSError:
            self.skipTest('symlinks unavailable')
        with self.assertRaises(ValueError):
            archive.prune()
        self.assertEqual(target.read_text(), 'untouched')


if __name__ == '__main__':
    unittest.main()
