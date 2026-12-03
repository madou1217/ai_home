"""Route relaunches before importing GTK or opening a second display connection."""

import sys
import time

from . import __version__
from .instance import claim, forward


def main(argv=None) -> int:
    args = list(sys.argv[1:] if argv is None else argv)
    if "--version" in args:
        print(f"aih-lumen {__version__}")
        return 0
    if any(arg in args for arg in ("--capabilities", "-h", "--help")):
        from .app import run
        return run(args)

    deadline = time.monotonic() + 10
    while True:
        sock, primary = claim()
        with sock:
            if primary:
                from .app import run
                return run(args, sock)
            code = forward(sock, args)
            if code is not None:
                return code
        if time.monotonic() >= deadline:
            print("Paste Lumen is still completing the previous release's shutdown", file=sys.stderr)
            return 1
        time.sleep(.1)
