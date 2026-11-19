package tunnel

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// detachedProcess is CREATE_NEW_CONSOLE's opposite: the child gets no console at
// all. The syscall package does not name it, so it is spelled out here rather
// than reached for in another module.
const detachedProcess = 0x00000008

// createNoWindow starts a console program without a console window. The
// syscall package does not name it either.
const createNoWindow = 0x08000000

// stillActive is what GetExitCodeProcess reports for a process that has not
// exited.
const stillActive = 259

// detach starts the keeper in its own process group and with no console.
//
// Windows has no sessions to leave, so these two flags do the same work: the
// group is what keeps a Ctrl-C meant for a chat from reaching the tunnel, and no
// console is what keeps a window from appearing and from holding the keeper to
// the terminal that started it.
func detach(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
	}
}

// terminate ends a process and every process it started. There is no signal to
// ask politely with on Windows, and TerminateProcess ends only the one process:
// the keeper's ssh.exe would be left holding the forward, to the old connection,
// with nothing left to stop it. taskkill /T walks the tree; when it cannot run,
// or cannot end the process, the process itself is still ended.
func terminate(process *os.Process) error {
	if process == nil {
		return nil
	}
	tree := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(process.Pid))
	// The keeper has no console, and a console program started from it would
	// open a window of its own.
	tree.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if tree.Run() == nil {
		return nil
	}
	err := process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

// alive reports whether a process id is still a process on this machine.
//
// The handle alone is not the answer: a process that has exited can still be
// opened while something holds a handle to it, so its exit code is what decides.
// A process that cannot be opened at all is treated as gone.
func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(handle)
	var code uint32
	if err := syscall.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	return code == stillActive
}
