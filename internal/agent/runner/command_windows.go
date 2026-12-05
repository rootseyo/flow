package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func runCommand(ctx context.Context, args []string) int32 {
	if ctx.Err() != nil {
		return -1
	}
	if !strings.EqualFold(filepath.Ext(args[0]), ".exe") {
		return -2
	}
	app, err := windows.UTF16PtrFromString(args[0])
	if err != nil {
		return -3
	}
	command, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return -3
	}
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return -3
	}
	directory, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return -3
	}
	env, err := windows.UTF16FromString("SystemRoot=" + root)
	if err != nil {
		return -3
	}
	// Windows requires a UTF-16 environment block to end with a double NUL.
	env = append(env, 0)

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return -3
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return -3
	}

	var process windows.ProcessInformation
	start := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	// Attach before the first instruction executes, so children cannot escape
	// job assignment between process creation and starting the task.
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(app, command, nil, nil, false, flags, &env[0], directory, &start, &process); err != nil {
		return -3
	}
	defer windows.CloseHandle(process.Thread)
	defer windows.CloseHandle(process.Process)
	if err := windows.AssignProcessToJobObject(job, process.Process); err != nil {
		_ = windows.TerminateProcess(process.Process, 1)
		return -3
	}
	if _, err := windows.ResumeThread(process.Thread); err != nil {
		return -3
	}
	for ctx.Err() == nil {
		status, err := windows.WaitForSingleObject(process.Process, 250)
		if err != nil {
			return -3
		}
		if status == windows.WAIT_OBJECT_0 {
			var code uint32
			if windows.GetExitCodeProcess(process.Process, &code) != nil || code > 255 {
				return -3
			}
			return int32(code)
		}
	}
	return -1
}
