package main

import (
	"omnikvm/internal/desk"
	"omnikvm/internal/platform"
)

func windowNative() desk.WindowNative {
	return desk.WindowNative{Begin: platform.BeginWindow, At: platform.WindowAt, Signal: platform.WindowSignal}
}
