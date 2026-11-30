//go:build windows

package main

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	modShell32     = syscall.NewLazyDLL("shell32.dll") // a KnownDLL
	pShellExecuteW = modShell32.NewProc("ShellExecuteW")
	createNoWindow = uint32(0x08000000)
)

// detach starts a helper without a console, so it can never write into shiptop's screen.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// openURL opens a web page in the default browser.
func openURL(u string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	target, err := syscall.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	r, _, _ := pShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1) // SW_SHOWNORMAL
	if r <= 32 {
		return errors.New("Windows could not open the browser")
	}
	return nil
}
