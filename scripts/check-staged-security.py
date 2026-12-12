#!/usr/bin/env python3
"""Run the pinned scanner on the Go packages represented by staged files."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def main(files):
    packages = sorted({f"./{Path(path).parent.as_posix()}" for path in files})
    if not packages:
        return 0

    with tempfile.TemporaryDirectory(prefix="grctool-gosec-") as directory:
        package_list = Path(directory) / "packages"
        report_path = Path(directory) / "report.json"
        package_list.write_bytes(b"".join(os.fsencode(package) + b"\0" for package in packages))
        env = dict(os.environ, GOSEC_PACKAGE_LIST=str(package_list), GOSEC_REPORT=str(report_path))
        # Leave stderr attached so a scanner crash or toolchain error is visible.
        result = subprocess.run(["make", "--no-print-directory", "security-scan-staged"], env=env)
        if result.returncode:
            print("gosec could not complete the scan.", file=sys.stderr)
            return 1
        try:
            report = json.loads(report_path.read_text())
            package_errors = report["Golang errors"]
            issues = report["Issues"]
        except (OSError, ValueError, KeyError, TypeError) as error:
            print(f"gosec did not produce a readable report: {error}", file=sys.stderr)
            return 1

    if package_errors:
        print("gosec could not analyze these packages:", file=sys.stderr)
        print(json.dumps(package_errors, indent=2), file=sys.stderr)
    if issues:
        print("Security issues found by gosec:")
        for issue in issues:
            print(f'{issue["file"]}:{issue["line"]}: {issue["rule_id"]} {issue["details"]}')
    return 1 if package_errors or issues else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
