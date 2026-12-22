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


def png(width: int, height: int, pixel, extra: bytes = b"") -> bytes:
    """Encode an 8-bit RGB PNG; `pixel(x, y)` returns an (r, g, b) tuple.

    `extra` is appended after IHDR as already-encoded chunks (metadata).
    """
    rows = bytearray()
    for y in range(height):
        rows.append(0)  # filter type 0 (none) per scanline
        for x in range(width):
            rows.extend(pixel(x, y))
    ihdr = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + extra
        + chunk(b"IDAT", zlib.compress(bytes(rows), 9))
        + chunk(b"IEND", b"")
    )


def itxt(keyword: bytes, text: bytes) -> bytes:
    """An uncompressed international text chunk (iTXt)."""
    payload = (
        keyword
        + b"\x00"
        + b"\x00\x00"  # no compression
        + b"\x00"  # empty language tag
        + b"\x00"  # empty translated keyword
        + text
    )
    return chunk(b"iTXt", payload)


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
    # A second unmarked picture: a picker with two visible images needs two
    # distinct files (identical bytes would dedupe into one asset).
    write("normal2.png", png(640, 480, gradient(640, 480)))

    # Markers come from the "-Rot" file name convention and from XMP labels;
    # the colour itself is cosmetic. Yellow has no file name convention, so its
    # fixture carries the label the way Lightroom writes it.
    write("synthetic-Rot.png", png(64, 48, solid(200, 20, 20)))
    xmp = (
        b'<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>'
        b'<x:xmpmeta xmlns:x="adobe:ns:meta/">'
        b'<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">'
        b'<rdf:Description xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmp:Label="Gelb"/>'
        b"</rdf:RDF></x:xmpmeta>"
        b'<?xpacket end="w"?>'
    )
    write(
        "synthetic-yellow.png",
        png(64, 48, solid(230, 200, 20), itxt(b"XML:com.adobe.xmp", xmp)),
    )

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
