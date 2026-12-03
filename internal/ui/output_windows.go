package ui

import (
	"os"

	"golang.org/x/sys/windows"
)

// PrepareOutput enables ANSI escapes for the Windows console for this invocation.
func PrepareOutput(file *os.File) func() {
	handle := windows.Handle(file.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return func() {}
	}
	enabled := mode | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if err := windows.SetConsoleMode(handle, enabled); err != nil {
		return func() {}
	}
	return func() { windows.SetConsoleMode(handle, mode) }
}
