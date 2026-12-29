package providers

import (
	"os/exec"
	"sync"
	"syscall"
)

func prepareAgentProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func containAgentProcess(cmd *exec.Cmd) (func(), error) {
	return sync.OnceFunc(func() {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			_ = cmd.Process.Kill()
		}
	}), nil
}
