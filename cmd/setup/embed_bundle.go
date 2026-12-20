//go:build setup_bundle && windows

package main

import _ "embed"

//go:embed payload/WinIslandPlus.exe
var embeddedApp []byte

//go:embed payload/icon.png
var embeddedIcon []byte
