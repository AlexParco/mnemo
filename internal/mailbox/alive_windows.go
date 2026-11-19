package mailbox

import "syscall"

// stillActive is what GetExitCodeProcess reports for a process that has not
// exited. The syscall package does not name it.
const stillActive = 259

// processAlive reports whether a process is still running on this machine.
//
// Signal 0 is not an answer here: on Windows, Process.Signal refuses everything
// but Kill, so every holder would look dead and a second chat with the same name
// would take the first one's mail. The process is opened and its exit code read
// instead, because a process that has exited can still be opened while something
// holds a handle to it.
//
// A process that exists but cannot be opened is still a process, as EPERM is on
// other systems: a pid that is not one is refused as an invalid parameter, not
// as access denied.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err == syscall.ERROR_ACCESS_DENIED {
		return true
	}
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
