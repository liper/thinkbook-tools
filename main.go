//go:build windows

package main

import (
	"os"

	"thinkbook-tools/internal/app"
)

func main() {
	os.Exit(app.Run(os.Args[1:]))
}
