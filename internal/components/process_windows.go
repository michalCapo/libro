package components

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

// processActivityInterval is how often a shell is checked for running commands;
// each check starts PowerShell.
func processActivityInterval() time.Duration { return 3 * time.Second }

func terminalHasChildren(pid int) bool {
	output, err := exec.Command("powershell", "-NoProfile", "-Command", "Get-CimInstance Win32_Process -Filter 'ParentProcessId = "+strconv.Itoa(pid)+"' | Select-Object -First 1 -ExpandProperty ProcessId").Output()
	return err == nil && len(output) > 0
}

func killTerminalProcess(process *os.Process) {
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(process.Pid), "/T", "/F").Run()
	_ = process.Kill()
}
