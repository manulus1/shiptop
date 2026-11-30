//go:build linux

package main

import (
	"os/exec"
	"syscall"
)

// detach starts a helper in its own session, without the terminal shiptop draws on.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// openURL opens a web page in the default browser.
func openURL(u string) error {
	cmd := exec.Command("xdg-open", u)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
