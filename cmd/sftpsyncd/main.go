package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

// version is stamped at release time via -X main.version.
var version = "dev"

func main() {
	if printVersionIfAsked(os.Args[1:], os.Stdout) {
		return
	}
	d := daemon.New()
	if err := d.Start(); err != nil {
		log.Fatalf("daemon start: %v", err)
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		log.Println("signal received, shutting down...")
		d.Shutdown()
	}()

	if err := d.ServeAPI(); err != nil {
		log.Fatalf("API server: %v", err)
	}
	log.Println("daemon stopped")
}

// printVersionIfAsked prints the version and reports whether it did, so the
// daemon exits before touching the registry, socket, or jobs.
func printVersionIfAsked(args []string, stdout io.Writer) bool {
	for _, arg := range args {
		if arg == "--version" || arg == "-version" {
			fmt.Fprintln(stdout, version)
			return true
		}
	}
	return false
}
