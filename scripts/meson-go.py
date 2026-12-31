"""Build the Go binary with the project's version metadata."""

import os
from pathlib import Path
import re
import subprocess
import sys


def git(*args):
    try:
        return subprocess.check_output(["git", *args], text=True, stderr=subprocess.DEVNULL).strip()
    except (OSError, subprocess.CalledProcessError):
        return "unknown"


go, source, output, profile = sys.argv[1:]
output = Path(output).resolve()
os.chdir(source)

version_file = Path("internal/version/version.go").read_text()
version = re.search(r'^const Current = "([^"]+)"', version_file, re.MULTILINE)
defines = {
    "main.Version": os.environ.get("VERSION") or version[1],
    "main.Commit": os.environ.get("COMMIT") or git("rev-parse", "--short", "HEAD"),
}

ldflags = []
for key, value in defines.items():
    assignment = f"{key}={value}"
    if any(character.isspace() for character in assignment):
        quote = '"' if '"' not in assignment else "'"
        if quote in assignment:
            raise ValueError(f"Go linker metadata for {key} contains both quote styles")
        assignment = f"{quote}{assignment}{quote}"
    ldflags.extend(["-X", assignment])
flags = []
if profile == "compact":
    flags.append("-trimpath")
    ldflags[:0] = ["-s", "-w"]
subprocess.run(
    [go, "build", "-mod=readonly", *flags, "-ldflags=" + " ".join(ldflags),
     "-o", output, "./cmd/server"],
    check=True,
)
