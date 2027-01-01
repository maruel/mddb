#!/usr/bin/env python3
"""Run the mddb development server with a temporary config directory.

Builds the server and runs it with a temporary config.toml that holds the
listen address and data directory. With --http :0 the kernel picks the port; the
"Starting server" log line reports it. --fake builds with the e2e build
tag, which selects the fake OAuth providers, the email outbox, the raised user
quota, and the 10000x rate-limit multiplier the e2e suite needs.
"""

import argparse
import os
import shutil
import signal
import subprocess
import sys
import tempfile

ROOT_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def run(cmd):
    """Run cmd to its end and return its exit code; an exception, such as from a signal, stops it first."""
    proc = subprocess.Popen(cmd, cwd=ROOT_DIR)
    try:
        return proc.wait()
    except BaseException:
        proc.terminate()
        proc.wait()
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--http", default=":8080", help='HTTP listen address (default: ":8080", use ":0" for a free port)'
    )
    parser.add_argument("--data-dir", default="./data", help="Content directory (default: ./data)")
    parser.add_argument(
        "--fake",
        action="store_true",
        help=(
            "Build with the e2e tag: fake OAuth providers, an email outbox, a raised user quota,"
            " and a 10000x rate-limit multiplier"
        ),
    )
    args = parser.parse_args()

    tmp_dir = tempfile.mkdtemp(prefix="mddb-dev-")
    try:
        config_path = os.path.join(tmp_dir, "config.toml")
        with open(config_path, "w") as f:
            f.write(f'[server]\nhttp = "{args.http}"\ndata_dir = "{args.data_dir}"\n')

        # Exit through SystemExit, so that a signal stops the child and removes
        # tmp_dir. Ignore the next ones: "uv run" forwards a signal that the
        # process group also gets, and it must not cut the cleanup short.
        def handle_signal(signum, frame):
            signal.signal(signal.SIGINT, signal.SIG_IGN)
            signal.signal(signal.SIGTERM, signal.SIG_IGN)
            sys.exit(128 + signum)

        signal.signal(signal.SIGINT, handle_signal)
        signal.signal(signal.SIGTERM, handle_signal)

        # Not "go run": it dies of a SIGTERM without stopping the server.
        binary = os.path.join(tmp_dir, "mddb")
        # Without a version, the server does not update itself to a release.
        build = ["go", "build", "-buildvcs=false", "-o", binary]
        if args.fake:
            build.extend(["-tags", "e2e"])
        build.append("./backend/cmd/mddb")
        code = run(build)
        if code:
            return code
        return run([binary, "-config-dir", tmp_dir])
    finally:
        shutil.rmtree(tmp_dir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
