package main

import (
	"omnikvm/internal/desk"
	"omnikvm/internal/platform"
)

func windowNative() desk.WindowNative {
	return desk.WindowNative{Show: platform.ShowWindow}
}
