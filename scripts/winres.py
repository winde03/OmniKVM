#!/usr/bin/env python3
"""Build one deterministic Windows resource object for Go's internal linker.

Example: python3 scripts/winres.py amd64 build/OmniKVM.iconset icon_windows_amd64.syso
"""
import argparse
import plistlib
from pathlib import Path
from struct import pack, pack_into, unpack_from

# COFF machine, IMAGE_REL_<machine>_ADDR32NB (RVA without the image base).
MACHINES = {"amd64": (0x8664, 3), "arm64": (0xAA64, 2)}
SIZES = (16, 32, 128, 256)
RT_ICON, RT_GROUP_ICON, RT_MANIFEST = 3, 14, 24
LANG_NEUTRAL = 0
VERSION = plistlib.loads((Path(__file__).parent / "Info.plist").read_bytes())["CFBundleShortVersionString"]
MANIFEST = b"""<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="OmniKVM" version="APP_VERSION.0" processorArchitecture="*"/>
  <description>OmniKVM</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
""".replace(b"APP_VERSION", VERSION.encode("ascii"))


def resources(iconset):
    group = bytearray(pack("<HHH", 0, 1, len(SIZES)))
    icons = {}
    for ident, size in enumerate(SIZES, 1):
        path = iconset / f"icon_{size}x{size}.png"
        png = path.read_bytes()
        if (len(png) < 33 or not png.startswith(b"\x89PNG\r\n\x1a\n\0\0\0\rIHDR")
                or unpack_from(">II", png, 16) != (size, size)):
            raise ValueError(f"{path} must be a {size} x {size} PNG")
        # GRPICONDIRENTRY uses 0 for 256px and a resource ID, not a file offset.
        side = size & 255
        group.extend(pack("<BBBBHHIH", side, side, 0, 0, 1, 32, len(png), ident))
        icons[ident] = {LANG_NEUTRAL: png}
    return {
        RT_ICON: icons,
        RT_GROUP_ICON: {1: {LANG_NEUTRAL: bytes(group)}},
        RT_MANIFEST: {1: {LANG_NEUTRAL: MANIFEST}},
    }


def build_object(arch, tree):
    machine, reloc_type = MACHINES[arch]
    raw = bytearray()
    leaves = []

    def directory(entries):
        # The three directory levels use section-relative offsets. The high
        # bit distinguishes a nested directory from an IMAGE_RESOURCE_DATA_ENTRY.
        offset = len(raw)
        raw.extend(pack("<IIHHHH", 0, 0, 0, 0, 0, len(entries)))
        raw.extend(bytes(8 * len(entries)))
        for index, (key, child) in enumerate(sorted(entries.items())):
            entry = offset + 16 + index * 8
            if isinstance(child, dict):
                pack_into("<II", raw, entry, key, directory(child) | 0x80000000)
            else:
                leaves.append((entry, key, child))
        return offset

    directory(tree)
    data_offset = len(raw) + 16 * len(leaves)
    relocations = bytearray()
    payload = bytearray()
    for entry, key, blob in leaves:
        pack_into("<II", raw, entry, key, len(raw))
        # Only the first DWORD of each data entry needs an RVA relocation.
        relocations.extend(pack("<IIH", len(raw), 0, reloc_type))
        raw.extend(pack("<IIII", data_offset + len(payload), len(blob), 0, 0))
        payload.extend(blob)
        payload.extend(bytes(-len(payload) % 4))
    raw.extend(payload)

    # One 20-byte COFF header, one 40-byte section header, raw data,
    # relocations, a static section symbol with its auxiliary record, and
    # an empty string table. Zero timestamps keep the build reproducible.
    n = len(leaves)
    reloc_offset = 60 + len(raw)
    header = pack("<HHIIIHH", machine, 1, 0, reloc_offset + len(relocations), 2, 0, 0)
    section = pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(raw), 60,
                   reloc_offset, 0, n, 0, 0x40300040)
    symbol = pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 1)
    aux = pack("<IHHIhBBH", len(raw), n, 0, 0, 1, 0, 0, 0)
    return header + section + raw + relocations + symbol + aux + pack("<I", 4)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("arch", choices=MACHINES)
    parser.add_argument("iconset", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    args.output.write_bytes(build_object(args.arch, resources(args.iconset)))


if __name__ == "__main__":
    main()
