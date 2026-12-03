//go:build !windows

package ui

import "os"

func PrepareOutput(_ *os.File) func() {
	return func() {}
}
