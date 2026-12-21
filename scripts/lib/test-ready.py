"""Bound fixture startup, including the readiness command itself.

Test timeouts start only after the fixtures are ready. Report just the
fixture name and state. Its command and logs can contain credentials.
"""

import os
import subprocess
import sys
import time


def wait(name, probe, seconds=90):
    end = time.monotonic() + seconds

    def run(args):
        left = end - time.monotonic()
        if left <= 0:
            return None
        try:
            result = subprocess.run(args, timeout=min(5, left), stdout=subprocess.PIPE,
                                    stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL)
        except subprocess.TimeoutExpired:
            return None
        if result.returncode == 0:
            return result.stdout.strip()
        return None

    state = "starting"
    while time.monotonic() < end:
        if run(probe) is not None:
            return
        if name.startswith("pid="):
            state = "running"
            try:
                os.kill(int(name[4:]), 0)
            except ProcessLookupError:
                raise SystemExit(f"{name} exited before readiness") from None
        else:
            status = run(["docker", "inspect", "--format", "{{.State.Status}}", name])
            if status in (b"exited", b"dead", b"removing"):
                raise SystemExit(f"{name} {status.decode()} before readiness")
            state = "running" if status == b"running" else "unavailable"
        time.sleep(min(0.3, max(0, end - time.monotonic())))
    raise SystemExit(f"{name} was not ready after {seconds}s ({state})")


if __name__ == "__main__":
    wait(sys.argv[1], sys.argv[2:])
