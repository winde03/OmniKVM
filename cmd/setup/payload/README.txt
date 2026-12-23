Build the Windows application here as OmniKVM.exe, then build ./cmd/setup
for the same GOARCH with -ldflags="-H=windowsgui -s -w". Remove OmniKVM.exe
from this folder before distributing source. No binary is checked in.
