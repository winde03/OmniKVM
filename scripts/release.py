"""Check both direct-download artifacts without running or installing them."""
import hashlib
import plistlib
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
from xml.etree import ElementTree as ET

version=plistlib.loads(Path('scripts/Info.plist').read_bytes())['CFBundleShortVersionString']
destination=Path(sys.argv[1]) if len(sys.argv)>1 else Path('dist') / ('OmniKVM-'+version)
mac=destination/'OmniKVM.pkg'
win=destination/'OmniKVM.exe'
assert set(destination.iterdir()) == {mac,win}
def verify_ui(binary):
    # The complete app UI must be embedded in the executable.
    for filename in ('index.html','app.js','style.css','mac.svg','win.svg','THIRD_PARTY_NOTICES.txt'):
        assert (Path('ui')/filename).read_bytes() in binary, filename
    assert '五屏布局预览'.encode() not in binary

data=win.read_bytes()
pe=struct.unpack_from('<I',data,60)[0]
assert data[:2]==b'MZ' and data[pe:pe+4]==b'PE\0\0'
assert struct.unpack_from('<H',data,pe+4)[0]==0x8664
assert struct.unpack_from('<H',data,pe+24+68)[0]==2
assert b'level="asInvoker" uiAccess="false"' in data
assert ('name="OmniKVM" version="'+version+'.0"').encode() in data
verify_ui(data)

with tempfile.TemporaryDirectory(dir='build') as tmp:
    root=Path(tmp)/'expanded'
    subprocess.run(['pkgutil','--expand-full',mac,root],check=True)
    product=ET.parse(root/'Distribution')
    assert product.findtext('title')=='OmniKVM'
    assert set(product.find('options').get('hostArchitectures').split(','))=={'x86_64','arm64'}
    component=root/'OmniKVM-component.pkg'
    metadata=ET.parse(component/'PackageInfo')
    assert metadata.getroot().get('install-location')=='/Applications'
    assert metadata.find('bundle').get('CFBundleShortVersionString')==version
    assert not (component/'Scripts').exists()
    app=component/'Payload'/'OmniKVM.app'
    subprocess.run(['codesign','--verify','--strict','--all-architectures',app],check=True)
    binary=app/'Contents/MacOS/OmniKVM'
    assert (binary.stat().st_mode & 0o111)==0o111
    for arch in ('arm64','x86_64'):
        thin=Path(tmp)/arch
        subprocess.run(['lipo',binary,'-thin',arch,'-output',thin],check=True)
        verify_ui(thin.read_bytes())

for f in (win,mac):
    print(f, f.stat().st_size, hashlib.sha256(f.read_bytes()).hexdigest())
