//go:build linux && cgo

package main

import (
	"github.com/getlantern/systray"
	"github.com/r1chjames/sftp-sync/internal/apiclient"
)

// version is stamped at release time via -X main.version.
var version = "dev"

func main() {
	systray.Run(onReady, onExit)
}

// ui is the `sftpsync ui` dashboard server this app spawned, if any.
var ui = &uiProcess{}

func onReady() {
	systray.SetTemplateIcon(iconData, iconData)
	systray.SetTooltip("sftpsync")

	client := apiclient.New()
	menu := buildMenu()
	r := newRefresher()

	// Start polling; update menu on each result.
	r.start(client, menu.update)

	// Handle menu clicks without blocking the tray event loop.
	go menu.eventLoop(r, client)
}

func onExit() {
	ui.stop()
}
