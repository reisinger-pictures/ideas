#!/usr/bin/env python3
"""Write deterministic synthetic fixtures for the end-to-end tests.

Only the Python standard library is used (zlib + struct), so the fixtures can
be regenerated anywhere without Pillow. The generated files are ignored by
git; see .gitignore next to this script.

Usage:
    python3 gen.py
"""
from __future__ import annotations

import os
import struct
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
OUT = os.path.join(HERE, "generated")


def chunk(tag: bytes, data: bytes) -> bytes:
    """One PNG chunk: length, tag, payload, CRC."""
    return (
        struct.pack(">I", len(data))
        + tag
        + data
        + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
    )


def png(width: int, height: int, pixel) -> bytes:
    """Encode an 8-bit RGB PNG; `pixel(x, y)` returns an (r, g, b) tuple."""
    rows = bytearray()
    for y in range(height):
        rows.append(0)  # filter type 0 (none) per scanline
        for x in range(width):
            rows.extend(pixel(x, y))
    ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"IDAT", zlib.compress(bytes(rows), 9))
        + chunk(b"IEND", b"")
    )


def gradient(width: int, height: int):
    """Horizontal/vertical gradient with a deterministic blue component."""

    def pixel(x: int, y: int):
        return (
            x * 255 // max(width - 1, 1),
            y * 255 // max(height - 1, 1),
            (x * 7 + y * 11) % 256,
        )

    return pixel


def solid(red: int, green: int, blue: int):
    def pixel(_x: int, _y: int):
        return (red, green, blue)

    return pixel


def write(name: str, data: bytes) -> None:
    path = os.path.join(OUT, name)
    with open(path, "wb") as handle:
        handle.write(data)
    print(f"wrote {path} ({len(data)} bytes)")


def main() -> None:
    os.makedirs(OUT, exist_ok=True)

    normal = png(800, 600, gradient(800, 600))
    write("normal.png", normal)

    # The red/yellow markers come from the "-Rot"/"-Gelb" file name convention
    # as well as from XMP labels; the colour itself is cosmetic.
    write("synthetic-Rot.png", png(64, 48, solid(200, 20, 20)))
    write("synthetic-Gelb.png", png(64, 48, solid(230, 200, 20)))

    # Truncated after the IHDR chunk: decoders must reject it cleanly.
    write("broken.png", normal[:40])

    lines = [
        f"Synthetische Textidee Zeile {i}: Ein langer erfundener Text für den "
        "Erfassungs- und Suchpfad, ohne echte Personen oder Inhalte."
        for i in range(1, 401)
    ]
    write("big.txt", ("\n".join(lines) + "\n").encode("utf-8"))


if __name__ == "__main__":
    main()
