//go:build linux || darwin

package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func taskProcess(args []string) process {
	return process{args: args, dir: "/", env: []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C"}}
}

func shellProcess(command, dir string) process {
	return process{args: []string{"/bin/sh", "-c", command}, dir: dir, env: commandEnvironment()}
}

func runCommand(ctx context.Context, p process) (int32, string) {
	var output tail
	cmd := exec.CommandContext(ctx, p.args[0], p.args[1:]...)
	cmd.Dir = p.dir
	cmd.Env = p.env
	cmd.Stdout, cmd.Stderr = &output, &output
	// Background children may keep the output pipe open after the command ends.
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	err := cmd.Run()
	if cmd.Process != nil {
		// Remove background descendants that stayed in the command's group.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if ctx.Err() != nil {
		return -1, output.String()
	}
	if err == nil {
		return 0, output.String()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		return int32(min(exit.ExitCode(), 255)), output.String()
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		return 0, output.String()
	}
	return -3, output.String()
}
