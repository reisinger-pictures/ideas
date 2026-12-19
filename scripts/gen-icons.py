#!/usr/bin/env python3
"""Generate the Ideas PWA PNG icons with the Python standard library only.

The artwork is a blue tile with a white lens and an orange spark, described in a
512 x 512 design space and supersampled for each output size. Run from anywhere:

    python3 scripts/gen-icons.py
"""

from __future__ import annotations

import struct
import zlib
from pathlib import Path

OUT = Path(__file__).resolve().parent.parent / "web" / "icons"
SIZES = (192, 512)

BLUE = (29, 78, 216)
WHITE = (255, 255, 255)
ORANGE = (245, 158, 11)

DESIGN = 512.0
FRAME_CENTER = (256.0, 248.0)
FRAME_RADIUS = 132.0
LENS_RADIUS = 60.0
SPARK_CENTER = (370.0, 142.0)
SPARK_RADIUS = 36.0
SAMPLES = 4  # 2 x 2 supersampling per pixel


def sample(x: float, y: float) -> tuple[int, int, int]:
    """Colour at a point in design space, topmost shape first."""
    if (x - SPARK_CENTER[0]) ** 2 + (y - SPARK_CENTER[1]) ** 2 <= SPARK_RADIUS**2:
        return ORANGE
    if (x - FRAME_CENTER[0]) ** 2 + (y - FRAME_CENTER[1]) ** 2 <= LENS_RADIUS**2:
        return BLUE
    if (x - FRAME_CENTER[0]) ** 2 + (y - FRAME_CENTER[1]) ** 2 <= FRAME_RADIUS**2:
        return WHITE
    return BLUE


def render(size: int) -> bytes:
    """Raw RGBA scanlines (filter type 0) for one icon."""
    scale = size / DESIGN
    rows = []
    for py in range(size):
        row = bytearray()
        for px in range(size):
            red = green = blue = 0
            for sy in range(2):
                for sx in range(2):
                    x = (px + (sx + 0.5) / 2) / scale
                    y = (py + (sy + 0.5) / 2) / scale
                    r, g, b = sample(x, y)
                    red += r
                    green += g
                    blue += b
            row.extend((red // SAMPLES, green // SAMPLES, blue // SAMPLES, 255))
        rows.append(b"\x00" + bytes(row))
    return b"".join(rows)


def chunk(tag: bytes, data: bytes) -> bytes:
    crc = zlib.crc32(tag + data) & 0xFFFFFFFF
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)


def png(size: int) -> bytes:
    header = struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(render(size), 9))
        + chunk(b"IEND", b"")
    )


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    for size in SIZES:
        path = OUT / f"icon-{size}.png"
        path.write_bytes(png(size))
        print(f"wrote {path} ({size}x{size})")


if __name__ == "__main__":
    main()
