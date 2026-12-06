#!/usr/bin/env python3
"""Point historical Quartus slot 0 at this host's first real slot.

A checkout from before the host pool file, such as 92bd7e20 (before
#2568 added fes-gcp-burst), has no entry for this machine. It locks
``/tmp/fes-quartus-pro-0.lock`` and ``/tmp/fes-quartus-lite-0.lock``.
Pools that know the host lock ``fes-quartus-<edition>-1.lock`` and
never look at slot 0, so the old job sat outside the slot system.

``flock`` locks an inode. A symlink at slot 0 whose target is this
host's first real slot makes the old checkout take that slot. New code
sees the holder on the real path. Slot 0 is not an extra slot. An old
checkout still only knows that one path, so it can occupy one real slot,
not a private one beside the pool.

``/tmp`` does not survive reboot. Powerboat's ``/tmp`` is a tmpfs, and
fes-gcp-burst boots with a clean ``/tmp``. Run ``install`` once now (it
replaces an unheld regular file at slot 0) and install the tmpfiles
snippet so boot recreates the symlink while ``/tmp`` is empty. The ``L``
line does not replace an existing file; that is what ``install`` is for,
and it refuses while a process holds the file, waits for it, or (a lock
taker such as an old checkout's lease) has it open. It also refuses when
it cannot read such a lock taker's descriptors, and names that pid.

    cd sources/misteross
    python3 scripts/quartus_pool_compat.py install --dry-run
    python3 scripts/quartus_pool_compat.py install
    python3 scripts/quartus_pool_compat.py print-tmpfiles
    sudo python3 scripts/quartus_pool_compat.py install \\
        --write-tmpfiles /etc/tmpfiles.d/fes-quartus-pool.conf

The pool itself comes from the host file, then ``LEASE_POOLS``. See
docs/design/quartus-hosts.md.
"""
from __future__ import annotations

import argparse
from dataclasses import dataclass
import errno
import fcntl
import os
from pathlib import Path
import re
import stat
import sys

ROOT = Path(__file__).resolve().parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import quartus_tools  # noqa: E402


def compat_links(slots: dict[str, tuple[str, ...]], directory: str | Path = "/tmp") -> list[tuple[Path, str]]:
    """``(slot 0 path, first real slot)`` for each edition that has a slot.

    No link when the first slot already is the historical path."""
    directory = Path(directory)
    links = []
    for edition in ("pro", "lite"):
        paths = slots.get(edition) or ()
        if not paths:
            continue
        link = directory / Path(quartus_tools.legacy_unlisted_lock(edition)).name
        target = paths[0]
        if str(link) == target:
            continue
        links.append((link, target))
    return links


def tmpfiles_snippet(links: list[tuple[Path, str]]) -> str:
    """systemd-tmpfiles lines. ``L`` creates a symlink only when the path is absent.

    It does not unlink a held lock. ``install`` is what replaces a regular
    file left behind by an old checkout, and only when nothing holds it.
    """
    lines = [
        "# Historical Quartus slot 0 is this host's first real slot, so a checkout",
        "# that predates the host pool file contends for a pool inode. /tmp is",
        "# cleared on boot; L creates the symlink when the path is missing.",
    ]
    for link, target in links:
        lines.append(f"L {link} - - - - {target}")
    return "\n".join(lines) + "\n"


def _scratch_path(link: Path, suffix: str) -> Path:
    return link.with_name(f".{link.name}.{os.getpid()}.{os.urandom(6).hex()}.{suffix}")


def _temp_symlink(link: Path, target: str) -> Path:
    for _ in range(8):
        candidate = _scratch_path(link, "link")
        try:
            candidate.symlink_to(target)
            return candidate
        except FileExistsError:
            continue
    raise quartus_tools.QuartusLeaseError(f"cannot allocate a temporary symlink beside {link}")


def _same_inode(left, right) -> bool:
    return left.st_dev == right.st_dev and left.st_ino == right.st_ino


class ProcessTable:
    """The /proc facts the installer reads, all under one root.

    Production reads /proc. Tests pass a tree of their own, so no case
    depends on what else runs on the host.
    """

    def __init__(self, root: str | os.PathLike = "/proc"):
        self.root = Path(root)

    def locks(self) -> str:
        """The kernel's lock table."""
        return (self.root / "locks").read_text(encoding="ascii", errors="replace")

    def pids(self) -> list[int]:
        return sorted(int(entry.name) for entry in self.root.iterdir() if entry.name.isdigit())

    def read(self, pid: int, name: str) -> bytes:
        """``<pid>/<name>``. FileNotFoundError or ProcessLookupError: pid has exited."""
        return (self.root / str(pid) / name).read_bytes()

    def descriptors(self, pid: int) -> list[Path]:
        """``<pid>/fd`` entries. PermissionError: the table is hidden from this user."""
        return list((self.root / str(pid) / "fd").iterdir())

    def protected_regular(self) -> int:
        """``fs.protected_regular``; 0, no protection assumed, when unreadable."""
        try:
            return int((self.root / "sys" / "fs" / "protected_regular").read_text())
        except (OSError, ValueError):
            return 0


@dataclass(frozen=True)
class _LockRecord:
    pid: int
    kind: str       # FLOCK, POSIX, OFDLCK, LEASE, ...
    waiting: bool   # a "->" line: a request blocked behind the lock above it


def _lock_records(processes: ProcessTable, identity) -> list[_LockRecord]:
    """The /proc/locks lines for the inode ``identity`` describes.

    A line is ``ID: [-> ]CLASS MODE ACCESS PID MAJ:MIN:INODE START END``.
    Reading it needs no access to anyone's descriptors."""
    key = f"{os.major(identity.st_dev):02x}:{os.minor(identity.st_dev):02x}:{identity.st_ino}"
    try:
        text = processes.locks()
    except OSError as error:
        raise quartus_tools.QuartusLeaseError(f"cannot read /proc/locks before replacing a lock: {error}") from error
    records = []
    for line in text.splitlines():
        fields = line.split()[1:]
        waiting = bool(fields) and fields[0] == "->"
        if waiting:
            fields = fields[1:]
        if len(fields) < 5 or fields[4] != key:
            continue
        try:
            pid = int(fields[3])
        except ValueError:
            pid = 0
        records.append(_LockRecord(pid, fields[0], waiting))
    return records


def _flock_holders(processes: ProcessTable, identity) -> set[int]:
    """PIDs holding, not waiting for, a flock on the inode."""
    return {record.pid for record in _lock_records(processes, identity)
            if record.kind == "FLOCK" and not record.waiting}


CAP_DAC_OVERRIDE = 1


@dataclass(frozen=True)
class _SlotAccess:
    """Who could open the guarded inode the way slot lock takers do.

    The lease's ``open(path, "a")`` and flock(1) both pass O_CREAT."""

    owner: int
    group: int
    mode: int
    acl: bool              # an access ACL can grant write beyond the mode bits
    sticky_refuses: bool   # fs.protected_regular refuses every non-owner

    @classmethod
    def of(cls, identity, directory, protected_regular: int, acl: bool) -> "_SlotAccess":
        # protected_regular refuses an O_CREAT open of an existing file in a
        # sticky world-writable directory (/tmp; group-writable too at 2)
        # unless the opener or the directory's owner owns the file.
        # Capabilities do not override it, so root cannot open a build
        # user's /tmp slot that way either.
        sticky_refuses = bool(
            directory is not None and directory.st_mode & stat.S_ISVTX
            and directory.st_uid != identity.st_uid
            and ((protected_regular >= 1 and directory.st_mode & stat.S_IWOTH)
                 or (protected_regular >= 2 and directory.st_mode & stat.S_IWGRP)))
        return cls(identity.st_uid, identity.st_gid, identity.st_mode, acl, sticky_refuses)

    def allows(self, fsuid: int, groups: set[int], capabilities: int) -> bool:
        if fsuid == self.owner:
            return True
        if self.sticky_refuses:
            return False
        if capabilities & (1 << CAP_DAC_OVERRIDE) or self.mode & stat.S_IWOTH or self.acl:
            return True
        return bool(self.mode & stat.S_IWGRP) and self.group in groups


def _slot_access(stream, guarded: Path, processes: ProcessTable) -> _SlotAccess:
    try:
        directory = guarded.parent.stat()
    except OSError:
        directory = None
    try:
        os.getxattr(stream.fileno(), "system.posix_acl_access")
        acl = True
    except OSError as error:
        # No ACL, or no ACL support. Any other answer could hide one.
        acl = error.errno not in (errno.ENODATA, errno.ENOTSUP, errno.EOPNOTSUPP)
    return _SlotAccess.of(os.fstat(stream.fileno()), directory, processes.protected_regular(), acl)


# Programs that take slot locks themselves, so they can sit between open(2)
# and flock(2) on a slot: Python (the lease in every checkout, including an
# old one still waiting on slot 0) and flock(1). comm is the script's name
# for a script run through its #! line, so argv[0] is checked as well.
#
# Quartus programs are not lock takers, and their descriptors are not read.
# quartus_sh never opens a slot file or calls flock(2) on one, so it cannot
# be partway through taking the old inode's lock. It can have that inode
# open only by inheriting a descriptor, and only a locked one is handed
# down: flock(1) runs its command with the descriptor it has locked, this
# tree's quartus_lease_fd passes the leased one, and the old checkout
# (92bd7e20) opens slots with Python's close-on-exec open() and passes
# nothing. While that lock is held, _lock_file's LOCK_NB fails and
# /proc/locks names the holder, before anything is replaced. So a running
# quartus_sh that hides its descriptors (it makes itself non-dumpable) and
# has no lock record on this inode does not block the install; one with a
# record does. The same goes for (sd-pam), ssh-agent and other hidden
# session processes.
_LOCK_TAKER = re.compile(r"(?:python|pypy)(?:\d+(?:\.\d+)*)?|flock")


def _lock_taker(processes: ProcessTable, pid: int, access: _SlotAccess) -> str | None:
    """pid's name when it could have opened the guarded inode to lock it.

    None for another program, an exited process, or credentials that cannot
    open the inode as a lock taker does. Unreadable facts count against the
    process: it stays a candidate."""
    try:
        comm = processes.read(pid, "comm").decode("utf-8", "replace").strip()
        program = processes.read(pid, "cmdline").split(b"\0", 1)[0].decode("utf-8", "replace")
    except (FileNotFoundError, ProcessLookupError):
        return None
    except OSError:
        comm, program = "unknown", None
    if program is not None and not any(_LOCK_TAKER.fullmatch(Path(name).name) for name in (comm, program) if name):
        return None
    try:
        status = processes.read(pid, "status").decode("utf-8", "replace")
    except (FileNotFoundError, ProcessLookupError):
        return None
    except OSError:
        return comm
    fields = {}
    for line in status.splitlines():
        name, separator, value = line.partition(":")
        if separator:
            fields[name] = value.split()
    try:
        if fields["State"][0] in ("Z", "X"):
            return None  # it has exited; its descriptors are closed
        fsgid = int(fields["Gid"][3])
        groups = {fsgid, *(int(group) for group in fields.get("Groups", ()))}
        allowed = access.allows(int(fields["Uid"][3]), groups, int(fields["CapEff"][0], 16))
    except (KeyError, IndexError, ValueError):
        return comm
    return comm if allowed else None


def _inode_users(stream, guarded: Path, processes: ProcessTable) -> tuple[set[int], dict[int, str]]:
    """Processes that have the guarded inode open, and lock takers whose
    descriptors this user cannot read (pid to name).

    Called while this process holds LOCK_EX on the inode and after the slot
    path has moved on. Once the lock is released, anything still holding
    the inode open could lock it: a lock no slot path leads to.

    /proc/locks decides first. LOCK_EX excludes every other flock holder,
    so the one held flock on the inode is this process's own, and every
    other record is a process with the inode open: a flock(2) waiter blocked
    behind us, as flock(1) waits, or a POSIX or OFD lock holder.

    The descriptor scan is the guard for a lock taker that has opened the
    inode but not locked it, which leaves no record. The old checkout's
    lease is like that for as long as it waits: it opens every slot once,
    then retries LOCK_NB every two seconds. Only lock takers are scanned.

    An open(2) still in flight has no descriptor yet, so no scan sees it.
    Checkouts with this change compare the locked descriptor with the path
    after flock and drop a lock on an inode the path no longer names
    (quartus_tools._lock_slot, _lock_file here). An old checkout cannot be
    changed; its window is the path lookup to descriptor install of one
    open(2).
    """
    identity = os.fstat(stream.fileno())
    users = set()
    for record in _lock_records(processes, identity):
        if record.kind == "FLOCK" and not record.waiting:
            continue
        if record.pid <= 0:
            raise quartus_tools.QuartusLeaseError(
                f"{guarded} has a {record.kind} lock record from a process this /proc cannot name; "
                "not replacing it")
        users.add(record.pid)
    access = _slot_access(stream, guarded, processes)
    hidden = {}
    try:
        pids = processes.pids()
    except OSError as error:
        raise quartus_tools.QuartusLeaseError(f"cannot inspect /proc before replacing a lock: {error}") from error
    for pid in pids:
        if pid in users:
            continue
        name = _lock_taker(processes, pid, access)
        if name is None:
            continue
        try:
            descriptors = processes.descriptors(pid)
        except (FileNotFoundError, ProcessLookupError):
            continue
        except PermissionError:
            hidden[pid] = name
            continue
        except OSError as error:
            raise quartus_tools.QuartusLeaseError(
                f"cannot inspect pid {pid} file descriptors before replacing a lock: {error}") from error
        for descriptor_path in descriptors:
            try:
                descriptor = int(descriptor_path.name)
                if pid == os.getpid() and descriptor == stream.fileno():
                    continue
                # stat follows the descriptor to the open file. A same-user
                # process can hold an fd we cannot stat (a privileged stdin,
                # a pts). That fd is not this slot: the slot is a file we
                # just locked and can stat. Skipping it keeps the install
                # from aborting on an unrelated descriptor.
                opened = descriptor_path.stat()
            except (FileNotFoundError, ProcessLookupError, PermissionError, ValueError):
                continue
            except OSError as error:
                raise quartus_tools.QuartusLeaseError(
                    f"cannot inspect pid {pid} file descriptors before replacing a lock: {error}") from error
            if _same_inode(opened, identity):
                users.add(pid)
                break
    return users, hidden


def _refuse_if_used(link: Path, stream, guarded: Path, processes: ProcessTable, what: str) -> None:
    users, hidden = _inode_users(stream, guarded, processes)
    if users:
        raise quartus_tools.QuartusLeaseError(
            f"{link} has its {what} open in pid {', '.join(str(pid) for pid in sorted(users))}; not replacing it")
    if hidden:
        named = ", ".join(f"{pid} ({name})" for pid, name in sorted(hidden.items()))
        raise quartus_tools.QuartusLeaseError(
            f"cannot inspect the file descriptors of pid {named}, a lock taker that could have {link}'s {what} "
            "open; not replacing it. Retry once it exits, or as a user who can read its descriptors")


def _lock_file(path: Path, description: str, processes: ProcessTable):
    """Open path and take its flock without waiting, on the inode path names now.

    open(2) can resolve the path just before a replacement lands, and the
    flock then holds an inode the path no longer names. Revalidate after
    flock, as the lease does, and open the path again on a mismatch."""
    for _ in range(8):
        try:
            stream = open(path, "a")
        except OSError as error:
            raise quartus_tools.QuartusLeaseError(f"cannot guard {description} at {path}: {error}") from error
        try:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            try:
                holders = _flock_holders(processes, os.fstat(stream.fileno()))
            finally:
                stream.close()
            pids = ", ".join(str(pid) for pid in sorted(holders)) or "another process"
            raise quartus_tools.QuartusLeaseError(
                f"{description} at {path} is held by pid {pids}; not replacing it") from error
        except OSError as error:
            stream.close()
            raise quartus_tools.QuartusLeaseError(f"cannot guard {description} at {path}: {error}") from error
        try:
            named = path.stat()
        except FileNotFoundError:
            named = None
        except OSError as error:
            stream.close()
            raise quartus_tools.QuartusLeaseError(f"cannot verify {description} at {path}: {error}") from error
        if named is not None and _same_inode(os.fstat(stream.fileno()), named):
            return stream
        stream.close()  # releases the lock on the inode the path left behind
    raise quartus_tools.QuartusLeaseError(f"{path} kept changing while guarding {description}")


def _replace_regular_file(link: Path, target: str, processes: ProcessTable) -> str:
    stream = _lock_file(link, "regular slot file", processes)
    backup = None
    replacement = None
    replaced = False
    try:
        identity = os.fstat(stream.fileno())
        try:
            current = link.lstat()
        except FileNotFoundError as error:
            raise quartus_tools.QuartusLeaseError(f"{link} changed while installing the compatibility link") from error
        if not stat.S_ISREG(current.st_mode) or not _same_inode(current, identity):
            raise quartus_tools.QuartusLeaseError(f"{link} changed while installing the compatibility link")

        for _ in range(8):
            candidate = _scratch_path(link, "backup")
            try:
                os.link(link, candidate)
                backup = candidate
                break
            except FileExistsError:
                continue
        if backup is None:
            raise quartus_tools.QuartusLeaseError(f"cannot preserve the original slot inode for {link}")
        if not _same_inode(backup.stat(), identity):
            raise quartus_tools.QuartusLeaseError(f"{link} changed while preserving its original inode")
        replacement = _temp_symlink(link, target)
        if not _same_inode(link.lstat(), identity):
            raise quartus_tools.QuartusLeaseError(f"{link} changed while installing the compatibility link")
        os.replace(replacement, link)
        replacement = None
        replaced = True

        _refuse_if_used(link, stream, link, processes, "original inode")
        backup.unlink()
        backup = None
        return f"replace file {link} -> {target}"
    finally:
        if replaced and backup is not None:
            # Restore the same inode before releasing our lock. Any old
            # checkout waiting on it then acquires the inode still named by
            # slot 0, rather than a detached lock.
            os.replace(backup, link)
            backup = None
        if replacement is not None:
            replacement.unlink(missing_ok=True)
        if backup is not None:
            backup.unlink(missing_ok=True)
        stream.close()


def _replace_symlink(link: Path, old_target: str, target: str, processes: ProcessTable) -> str:
    guarded_path = Path(os.path.realpath(link))
    stream = _lock_file(guarded_path, "old compatibility target", processes)
    backup = None
    replacement = None
    replaced = False
    try:
        backup = _temp_symlink(link, old_target)
        replacement = _temp_symlink(link, target)
        if not link.is_symlink() or os.readlink(link) != old_target:
            raise quartus_tools.QuartusLeaseError(f"{link} changed while installing the compatibility link")
        os.replace(replacement, link)
        replacement = None
        replaced = True
        _refuse_if_used(link, stream, guarded_path, processes, "old target")
        backup.unlink()
        backup = None
        return f"replace symlink {link} -> {target}"
    finally:
        if replaced and backup is not None:
            os.replace(backup, link)
            backup = None
        if replacement is not None:
            replacement.unlink(missing_ok=True)
        if backup is not None:
            backup.unlink(missing_ok=True)
        stream.close()


def apply_link(link: Path, target: str, *, dry_run: bool = False, processes: ProcessTable | None = None) -> str:
    """Make ``link`` a symlink to ``target`` without detaching an active lock.

    ``processes`` is the /proc to consult; tests pass their own."""
    if processes is None:
        processes = ProcessTable()
    if not link.parent.is_dir():
        raise quartus_tools.QuartusLeaseError(f"{link.parent} is not a directory")
    for _ in range(8):
        if link.is_symlink():
            current = os.readlink(link)
            if current == target:
                return f"keep {link} -> {target}"
            if dry_run:
                return f"replace symlink {link} -> {target} (was {current})"
            return _replace_symlink(link, current, target, processes)
        if link.exists():
            if not link.is_file():
                raise quartus_tools.QuartusLeaseError(f"{link} exists and is not a file or a symlink")
            if dry_run:
                try:
                    holders = _flock_holders(processes, link.stat())
                except FileNotFoundError:
                    continue
                if holders:
                    raise quartus_tools.QuartusLeaseError(
                        f"{link} is a regular file held by pid {', '.join(str(pid) for pid in sorted(holders))}; "
                        "not replacing a held lock")
                return f"replace file {link} -> {target}"
            return _replace_regular_file(link, target, processes)
        if dry_run:
            return f"link {link} -> {target}"
        try:
            # symlink(2) is atomic and never replaces an old checkout's file.
            # If it wins the create race, the old checkout follows the link;
            # if it loses, the next pass guards that regular inode.
            link.symlink_to(target)
            return f"link {link} -> {target}"
        except FileExistsError:
            continue
    raise quartus_tools.QuartusLeaseError(f"{link} kept changing while installing the compatibility link")


def install_links(links: list[tuple[Path, str]], *, dry_run: bool = False,
                  processes: ProcessTable | None = None) -> list[str]:
    return [apply_link(link, target, dry_run=dry_run, processes=processes) for link, target in links]


def main(argv: list[str] | None = None, *, processes: ProcessTable | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("action", choices=("install", "print-tmpfiles"))
    parser.add_argument("--dry-run", action="store_true", help="print the symlink changes and make none")
    parser.add_argument("--link-dir", default="/tmp", help="directory for the slot 0 symlinks (default /tmp)")
    parser.add_argument("--write-tmpfiles", metavar="PATH",
                        help="write the boot snippet to PATH (needs root for /etc/tmpfiles.d)")
    args = parser.parse_args(argv)
    try:
        links = compat_links(quartus_tools.resolve_pool().slots, args.link_dir)
        snippet = tmpfiles_snippet(links)
        if args.action == "print-tmpfiles":
            sys.stdout.write(snippet)
            return 0
        for message in install_links(links, dry_run=args.dry_run, processes=processes):
            print(message)
        if args.write_tmpfiles:
            if args.dry_run:
                print(f"would write {args.write_tmpfiles}")
            else:
                Path(args.write_tmpfiles).write_text(snippet)
                print(f"wrote {args.write_tmpfiles}")
        return 0
    except quartus_tools.QuartusLeaseError as error:
        print(f"quartus_pool_compat: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
