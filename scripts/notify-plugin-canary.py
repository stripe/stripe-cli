#!/usr/bin/env python3
"""Validate untrusted per-version results before invoking the trusted notifier."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys


def read_results(path):
    if path.is_symlink():
        raise ValueError("Result file must not be a symlink")
    if not path.exists():
        return []
    with path.open("rb") as source:
        data = source.read(65537)
    if len(data) > 65536:
        raise ValueError("Result file exceeds the size limit")
    lines = data.decode("utf-8").splitlines()
    # Match RECENT_VERSIONS_TO_TEST in plugin-canary.yml.
    if len(lines) > 10:
        raise ValueError("Too many plugin results")
    results = []
    versions = set()
    for line in lines:
        result = json.loads(line)
        if not isinstance(result, dict) or set(result) != {"version", "result"}:
            raise ValueError("Invalid plugin result fields")
        version = result["version"]
        if (
            not isinstance(version, str)
            or len(version) > 100
            or not re.fullmatch(
                r"[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?",
                version,
            )
            or version in versions
            or result["result"] not in ("success", "failure")
        ):
            raise ValueError("Invalid plugin version or outcome")
        versions.add(version)
        results.append(result)
    return results


def main():
    # Validate the entire file before sending any notification.
    results = read_results(Path(sys.argv[1]))
    if not results:
        print("No completed plugin results; skipping notifications")
        return 0
    failed = False
    for result in results:
        version = result["version"]
        env = dict(
            os.environ,
            OVERALL_RESULT=result["result"],
            PAGERDUTY_DEDUP_KEY=f"plugin-canary-projects-{version}",
            PAGERDUTY_SUMMARY=f"Plugin canary: projects@{version} failed. Investigate: {os.environ['GH_RUN_URL']}",
            PAGERDUTY_RESOLVE_SUMMARY=f"Plugin canary: projects@{version} is passing again",
            PAGERDUTY_SEVERITY="warning",
        )
        # notify.sh exits 1 after a trigger, including in dry-run mode. Deliver
        # every completed version before propagating failures to this job.
        status = subprocess.run(
            ["bash", str(Path(__file__).with_name("notify.sh"))], env=env
        )
        failed = failed or status.returncode != 0
    return int(failed)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, UnicodeError) as error:
        print(f"Invalid plugin notification results: {error}", file=sys.stderr)
        sys.exit(1)
