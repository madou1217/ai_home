"""Allow `python3 -m lumen_linux` execution."""

from .entrypoint import main

if __name__ == "__main__":
    raise SystemExit(main())
