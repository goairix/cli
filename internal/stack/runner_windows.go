//go:build windows

package stack

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	cmd := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH")
	out, err := cmd.Output()
	if err != nil {
		return p != nil
	}
	return len(out) > 0 && containsPID(string(out), strconv.Itoa(pid))
}

func containsPID(out, pid string) bool {
	for i := 0; i+len(pid) <= len(out); i++ {
		if out[i:i+len(pid)] == pid {
			return true
		}
	}
	return false
}

func stopProcessGroup(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T").Run()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}
