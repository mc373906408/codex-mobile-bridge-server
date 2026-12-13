#!/usr/bin/env python3
"""Archive one Compose project's Docker logs with a shared age/size budget."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import queue
import re
import signal
import subprocess
import threading
import time

SERVICES = ('https', 'server', 'vnts', 'database')
MAX_LINE = 131072
NAME = re.compile(r'^(https|server|vnts|database)-[0-9T-]+\.jsonl$')
TIMESTAMP = re.compile(r'^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{9}Z$')
SECRET = re.compile(r'(?i)(\b(?:authorization|cookie|password|token|secret|csrf)\b["\s:=]+)[^\s,;]+')
BEARER = re.compile(r'(?i)\bBearer\s+[^\s,;"\']+')
QUERY = re.compile(r'(/[^\s"<>?]*\?)[^\s"<>]*')


def sanitized(message):
    # Existing Nginx errors can contain full request URLs. Do not persist queries.
    return SECRET.sub(r'\1[redacted]', BEARER.sub('Bearer [redacted]', QUERY.sub(r'\1[redacted]', message)))


class Archive:
    def __init__(self, root, max_bytes=5_000_000_000, days=7, segment_bytes=16_000_000, clock=time.time):
        if root.is_symlink():
            raise ValueError('Log root must not be a symlink')
        self.root = root.resolve()
        self.root.mkdir(parents=True, exist_ok=True, mode=0o700)
        os.chmod(self.root, 0o700)
        self.clock, self.days = clock, days
        self.max_bytes, self.segment_bytes = max_bytes, min(segment_bytes, max_bytes // 2)
        self.cursor_path = self.root / 'cursors.json'
        if self.cursor_path.is_symlink():
            raise ValueError('Cursor must not be a symlink')
        self.cursors = json.loads(self.cursor_path.read_text()) if self.cursor_path.exists() else {}
        self.active, self.sequence = {}, 0
        self.prune()

    def files(self):
        rows = []
        for p in self.root.iterdir():
            if NAME.fullmatch(p.name):
                if p.is_symlink() or not p.is_file():
                    raise ValueError('Unexpected archive entry')
                first = datetime.strptime(p.name.split('-')[1], '%Y%m%dT%H%M%S').replace(tzinfo=timezone.utc).timestamp()
                rows.append((first, p, p.stat().st_size))
        return sorted(rows)

    def prune(self, incoming=0):
        rows = self.files()
        total = sum(size for _, _, size in rows)
        # Reserve space for cursor and lock metadata within the configured budget.
        budget = self.max_bytes - 65536
        cutoff = self.clock() - self.days * 86400
        for modified, p, size in rows:
            if modified >= cutoff and total + incoming <= budget:
                continue
            p.unlink()
            total -= size
            self.active = {service: value for service, value in self.active.items() if value[0] != p}
        if total + incoming > budget:
            raise ValueError('A record exceeds the archive budget')

    def append(self, service, container, stamp, message, ordinal):
        if service not in SERVICES or not TIMESTAMP.fullmatch(stamp):
            raise ValueError('Invalid source metadata')
        when = datetime.fromisoformat(stamp[:-1] + '+00:00').timestamp()
        if when < self.clock() - self.days * 86400:
            return
        cursor = self.cursors.get(service, {})
        if cursor.get('container') == container and (stamp < cursor['time'] or stamp == cursor['time'] and ordinal <= cursor.get('count', 0)):
            return
        payload = sanitized(message)
        try:
            payload = json.loads(payload)
        except ValueError:
            pass
        record = {'time': stamp, 'service': service, 'container': container[:12], 'record': payload}
        raw = (json.dumps(record, ensure_ascii=False, separators=(',', ':')) + '\n').encode()
        if len(raw) > MAX_LINE * 2:
            raise ValueError('Oversized log record')
        self.prune(len(raw))
        hour = int(when // 3600)
        current = self.active.get(service)
        if current is None or current[1] != hour or current[0].stat().st_size + len(raw) > self.segment_bytes:
            self.sequence += 1
            suffix = datetime.fromtimestamp(when, timezone.utc).strftime('%Y%m%dT%H%M%S')
            p = self.root / f'{service}-{suffix}-{time.time_ns()}-{self.sequence}.jsonl'
            with p.open('xb'):
                pass
            os.chmod(p, 0o600)
            current = self.active[service] = (p, hour)
        with current[0].open('ab') as stream:
            stream.write(raw)
        self.cursors[service] = {'container': container, 'time': stamp, 'count': ordinal}
        self.checkpoint()

    def checkpoint(self):
        temporary = self.root / 'cursors.json.tmp'
        if temporary.is_symlink():
            raise ValueError('Cursor temporary must not be a symlink')
        with temporary.open('w', encoding='utf-8') as stream:
            json.dump(self.cursors, stream, separators=(',', ':'))
        os.chmod(temporary, 0o600)
        os.replace(temporary, self.cursor_path)


def follow(project, service, archive, output, stop):
    name = f'{project}-{service}-1'
    while not stop.is_set():
        try:
            container = subprocess.check_output(['docker', 'inspect', '--format', '{{.Id}}', name],
                                                stderr=subprocess.DEVNULL, text=True, timeout=10).strip()
            cursor = dict(archive.cursors.get(service, {}))
            same = cursor.get('container') == container
            since = cursor['time'] if same else datetime.fromtimestamp(time.time() - archive.days * 86400, timezone.utc).isoformat()
            process = subprocess.Popen(['docker', 'logs', '--follow', '--timestamps', '--since', since, container],
                                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            seen_stamp, ordinal = '', 0
            def terminate(current=process):
                while not stop.wait(0.5):
                    if current.poll() is not None:
                        return
                if current.poll() is None:
                    current.terminate()
            watcher = threading.Thread(target=terminate, daemon=True)
            watcher.start()
            try:
                while not stop.is_set():
                    raw = process.stdout.readline(MAX_LINE + 1)
                    if not raw:
                        break
                    if len(raw) > MAX_LINE:
                        # Never persist an unbounded application/error payload.
                        while raw and not raw.endswith(b'\n'):
                            raw = process.stdout.readline(MAX_LINE + 1)
                        output.put(('collector', service, 'oversized_record_omitted'))
                        continue
                    stamp, _, text = raw.decode('utf-8', 'replace').rstrip('\r\n').partition(' ')
                    if not TIMESTAMP.fullmatch(stamp):
                        continue
                    ordinal = ordinal + 1 if stamp == seen_stamp else 1
                    seen_stamp = stamp
                    if same and (stamp < cursor['time'] or stamp == cursor['time'] and ordinal <= cursor.get('count', 0)):
                        continue
                    output.put((service, container, stamp, text, ordinal))
            finally:
                if process.poll() is None:
                    process.terminate()
                process.wait(timeout=10)
                process.stdout.close()
        except (OSError, subprocess.SubprocessError, ValueError) as error:
            output.put(('collector', service, type(error).__name__))
        stop.wait(2)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--project', required=True)
    parser.add_argument('--directory', type=Path, required=True)
    parser.add_argument('--max-bytes', type=int, default=5_000_000_000)
    parser.add_argument('--days', type=int, default=7)
    parser.add_argument('--buffer-reserve-bytes', type=int, default=128_000_000,
                        help='Reserve the existing four 3x10MiB Docker buffers within the total budget')
    parser.add_argument('--prune-only', action='store_true')
    args = parser.parse_args()
    if not re.fullmatch(r'[a-z0-9][a-z0-9_-]{0,62}', args.project) or args.max_bytes - args.buffer_reserve_bytes < 1_000_000 or args.buffer_reserve_bytes < 0 or not 1 <= args.days <= 365:
        parser.error('Invalid project or retention policy')
    import fcntl
    if args.directory.is_symlink():
        raise ValueError('Log root must not be a symlink')
    args.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    lock_path = args.directory / 'collector.lock'
    if lock_path.is_symlink():
        raise ValueError('Lock must not be a symlink')
    lock = lock_path.open('a')
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    archive = Archive(args.directory, args.max_bytes - args.buffer_reserve_bytes, args.days)
    if args.prune_only:
        return
    stop, output = threading.Event(), queue.Queue(maxsize=1024)
    for sig in (signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, lambda *_: stop.set())
    workers = [threading.Thread(target=follow, args=(args.project, service, archive, output, stop), daemon=True)
               for service in SERVICES]
    for worker in workers:
        worker.start()
    try:
        while not stop.is_set():
            try:
                item = output.get(timeout=10)
            except queue.Empty:
                archive.prune()
                continue
            if item[0] == 'collector':
                print(json.dumps({'service': item[1], 'collector': item[2]}), flush=True)
            else:
                archive.append(*item)
    finally:
        stop.set()
    archive.checkpoint()


if __name__ == '__main__':
    main()
