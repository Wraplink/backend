"""Build a disposable CI inventory. Never modify the actual migrations directory."""
import hashlib
from pathlib import Path
import re
import subprocess
import sys


def git(*args):
    return subprocess.check_output(["git", *args])


def files(ref):
    return git("ls-tree", "-r", "--name-only", ref, "migrations").decode().splitlines()


def index(paths):
    result = {}
    for path in paths:
        match = re.fullmatch(r"migrations/(\d{6})_([a-z0-9_]+)\.(up|down)\.sql", path)
        if not match:
            raise SystemExit("Invalid migration path " + path)
        number, name, direction = match.groups()
        pair = result.setdefault(int(number), {})
        if direction in pair or any(name != value for value in pair.values()):
            raise SystemExit("Conflicting migration " + path)
        pair[direction] = name
    if any("up" not in pair for pair in result.values()):
        raise SystemExit("Orphan down migration")
    return result


def main(base, target):
    original = files(base)
    current = sorted(str(p) for p in Path("migrations").iterdir())
    old, new = index(original), index(current)
    for v in old.keys() & new.keys():
        if old[v] != new[v]:
            raise SystemExit(f"Published migration pair changed at {v}")
    for path in original:
        if path not in current or Path(path).read_bytes() != git("show", base + ":" + path):
            raise SystemExit("Published migration changed or missing " + path)
    for v in new.keys() - old.keys():
        if v <= max(old) or "down" not in new[v]:
            raise SystemExit(f"Backfill or missing rollback at {v}")
    dest = Path(target)
    dest.mkdir()
    sql = {}
    for path in current:
        if Path(path).is_symlink():
            raise SystemExit("Symlink migration " + path)
        sql[path] = Path(path).read_bytes()
    # During the stacked PR window compare the two live dependency heads.
    # A missing file in a partially integrated series must never be filled in.
    for start, stop, ref in [(140, 147, "refs/edge/finance"), (148, 148, "refs/edge/crypto")]:
        if stop in old:
            continue
        required = set(range(start, stop + 1))
        incoming = files(ref)
        index(incoming)
        if required & new.keys() and not required <= new.keys():
            raise SystemExit("Incomplete series " + ref)
        for path in incoming:
            version = int(Path(path).name[:6])
            if 140 <= version <= stop:
                blob = git("show", ref + ":" + path)
                if version < start or version in new:
                    if sql.get(path) != blob:
                        raise SystemExit("Dependency drift " + path)
                else:
                    sql[path] = blob
    combined = index(sql)
    if not set(range(139, 150)) <= combined.keys():
        raise SystemExit("Missing migration between 139 and 149")
    manifest = Path("scripts/edge-release.sha256").read_text().splitlines()
    actual = [hashlib.sha256(sql[p]).hexdigest() + "  " + p for p in sorted(sql)
              if int(Path(p).name[:6]) <= 149]
    if actual != sorted(manifest, key=lambda line: line.split()[1]):
        raise SystemExit("Reviewed migration checksums or inventory changed")
    for path, data in sql.items():
        (dest / Path(path).name).write_bytes(data)


if __name__ == "__main__":
    main(*sys.argv[1:])
