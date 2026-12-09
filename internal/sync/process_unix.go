//go:build unix

package sync

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"syscall"
)

func privatePermissions(mode fs.FileMode) bool { return mode.Perm()&0o077 == 0 }

func runProcess(_ context.Context, cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	kill := func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.Cancel = kill
	if err := cmd.Start(); err != nil {
		return err
	}
	// Also catch lingering helpers after the Git parent has exited, including
	// when WaitDelay closes inherited pipes.
	defer func() {
		_ = kill()
	}()
	return cmd.Wait()
}
