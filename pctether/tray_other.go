//go:build !windows

package main

import "fmt"

func cmdTray() {
	fmt.Println("pctether tray is only supported on Windows; use 'pctether up' or 'pctether auto'")
}
