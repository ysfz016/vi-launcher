"""Join thin Mach-O executables into one universal (fat) binary, like `lipo -create`.

usage: python3 fatmacho.py OUT THIN1 THIN2 ...
"""
import struct
import sys

FAT_MAGIC = 0xCAFEBABE
MH_MAGIC_64 = 0xFEEDFACF
ALIGN = 14  # 2^14 = 16 KiB, what lipo uses for arm64 and x86_64


def main(out, thins):
    slices = []
    for path in thins:
        data = open(path, "rb").read()
        magic, cputype, cpusubtype = struct.unpack_from("<III", data, 0)
        if magic != MH_MAGIC_64:
            sys.exit(f"{path}: not a 64-bit little-endian Mach-O")
        slices.append((cputype, cpusubtype & 0x00FFFFFF, data))
    header = struct.pack(">II", FAT_MAGIC, len(slices))
    offset = len(header) + 20 * len(slices)
    arch_entries, body = b"", b""
    for cputype, cpusubtype, data in slices:
        aligned = (offset + (1 << ALIGN) - 1) & ~((1 << ALIGN) - 1)
        body += b"\0" * (aligned - offset) + data
        arch_entries += struct.pack(">IIIII", cputype, cpusubtype, aligned, len(data), ALIGN)
        offset = aligned + len(data)
    with open(out, "wb") as f:
        f.write(header + arch_entries + body)
    # Check: each slice reads back identical.
    blob = open(out, "rb").read()
    for i, (_, _, data) in enumerate(slices):
        _, _, off, size, _ = struct.unpack_from(">IIIII", blob, 8 + 20 * i)
        assert blob[off:off + size] == data
    print(f"{out}: universal binary with {len(slices)} architectures")


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2:])
