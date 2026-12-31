//go:build linux && cgo

package main

import _ "embed"

//go:embed icon.png
var iconData []byte
