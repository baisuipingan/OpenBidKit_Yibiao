//go:build linux || darwin

package wordconvert

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// LibreOffice and OCR launch child processes that use the same job directory.
func cancelProcessTree(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
