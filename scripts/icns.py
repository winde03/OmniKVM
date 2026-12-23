"""Bundle the native PNG renditions in an ICNS container."""
from pathlib import Path
import struct
parts = []
for tag, size in [
    ('icp4', '16x16'), ('icp5', '32x32'), ('ic07','128x128'),
    ('ic08', '256x256'), ('ic09','512x512'), ('ic10','512x512@2x'),
    ('ic11', '16x16@2x'), ('ic12','32x32@2x'), ('ic13','128x128@2x'),
    ('ic14','256x256@2x')
]:
    content = Path('build/OmniKVM.iconset/icon_' + size + '.png').read_bytes()
    assert content.startswith(b'\x89PNG')
    parts.append(struct.pack('>4sI', tag.encode(), 8 + len(content)) + content)
body = b''.join(parts)
Path('build/OmniKVM.icns').write_bytes(b'icns'+struct.pack('>I',8+len(body))+body)
