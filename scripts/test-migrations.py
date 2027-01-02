"""Run against a clean checkout after the dependency refs have been fetched."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

root = Path.cwd()
base = sys.argv[1]
for case in ("duplicate", "changed", "missing", "drift", "missing150", "changed150", "missing151", "missing152", "missing153", "unreviewed"):
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        shutil.copytree("migrations", work / "migrations")
        (work / "scripts").symlink_to(root / "scripts")
        folder = work / "migrations"
        if case == "duplicate":
            (folder / "000149_collision.up.sql").touch()
        elif case == "changed":
            (folder / "000139_factory_reset.up.sql").write_text("-- changed")
        elif case == "missing":
            for file in folder.glob("000149_*"):
                file.unlink()
        elif case == "drift":
            (folder / "000149_edge_affinity.up.sql").write_text("-- drift")
        elif case == "missing150":
            for file in folder.glob("000150_*"):
                file.unlink()
        elif case == "missing151":
            for file in folder.glob("000151_*"):
                file.unlink()
        elif case == "missing152":
            for file in folder.glob("000152_*"):
                file.unlink()
        elif case == "missing153":
            for file in folder.glob("000153_*"):
                file.unlink()
        elif case == "changed150":
            (folder / "000150_proxy_session_only.up.sql").write_text("-- drift")
        else:
            # A valid-looking future pair must not be accepted without review.
            (folder / "000154_unreviewed.up.sql").write_text("SELECT 1;")
            (folder / "000154_unreviewed.down.sql").write_text("SELECT 1;")
        result = subprocess.run([sys.executable, "scripts/check-migrations.py", base, "out"],
                                cwd=work, env=dict(os.environ, GIT_DIR=str(root / ".git")),
                                capture_output=True, text=True)
        if result.returncode != 1 or "Traceback" in result.stderr:
            raise SystemExit(f"Unexpected {case} result {result.stderr}")
        print("Rejected", case)
