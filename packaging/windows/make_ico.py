#!/usr/bin/env python3
"""Convert a PNG image into a Windows .ico file (PNG-in-ICO format, Vista+) using stdlib only."""
import struct
import sys
from pathlib import Path


def png_dimensions(data: bytes) -> tuple[int, int]:
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        raise ValueError("Input file is not a valid PNG")
    width, height = struct.unpack(">II", data[16:24])
    return width, height


def main() -> None:
    if len(sys.argv) != 3:
        print("Usage: make_ico.py <input.png> <output.ico>", file=sys.stderr)
        sys.exit(1)

    src = Path(sys.argv[1])
    dst = Path(sys.argv[2])
    png_bytes = src.read_bytes()
    w, h = png_dimensions(png_bytes)

    # ICO header: reserved(2), type=1(2), count=1(2)
    header = struct.pack("<HHH", 0, 1, 1)
    # Width/height byte: 0 encodes 256+ in ICO directory entry
    bw = 0 if w >= 256 else w
    bh = 0 if h >= 256 else h
    # Directory entry: w(1), h(1), colors(1), reserved(1), planes(2), bpp(2), size(4), offset(4)
    entry = struct.pack("<BBBBHHII", bw, bh, 0, 0, 1, 32, len(png_bytes), 6 + 16)

    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_bytes(header + entry + png_bytes)


if __name__ == "__main__":
    main()
