"""Run against a clean checkout after the dependency refs have been fetched."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

root = Path.cwd()
base = sys.argv[1]
for case in ("duplicate", "changed", "missing", "drift"):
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
        else:
            (folder / "000149_edge_affinity.up.sql").write_text("-- drift")
        result = subprocess.run([sys.executable, "scripts/check-migrations.py", base, "out"],
                                cwd=work, env=dict(os.environ, GIT_DIR=str(root / ".git")),
                                capture_output=True, text=True)
        if result.returncode != 1 or "Traceback" in result.stderr:
            raise SystemExit(f"Unexpected {case} result {result.stderr}")
        print("Rejected", case)
