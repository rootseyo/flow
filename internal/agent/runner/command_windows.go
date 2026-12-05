package runner

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func taskProcess(args []string) process {
	root := os.Getenv("SystemRoot")
	return process{args: args, dir: root, env: []string{"SystemRoot=" + root}}
}

// shellProcess runs a command with Windows PowerShell. The command is passed
// encoded, so no quoting rules of the Windows command line apply to it.
func shellProcess(command, dir string) process {
	units := utf16.Encode([]rune(command))
	raw := make([]byte, 2*len(units))
	for i, unit := range units {
		raw[2*i], raw[2*i+1] = byte(unit), byte(unit>>8)
	}
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	return process{
		args: []string{shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw)},
		dir:  dir, env: commandEnvironment(),
	}
}

func runCommand(ctx context.Context, p process) (int32, string) {
	var output tail
	code := start(ctx, p, &output)
	return code, output.String()
}

func start(ctx context.Context, p process, output *tail) int32 {
	if ctx.Err() != nil {
		return -1
	}
	if !filepath.IsAbs(p.args[0]) || !strings.EqualFold(filepath.Ext(p.args[0]), ".exe") {
		return -2
	}
	if !filepath.IsAbs(p.dir) {
		return -3
	}
	app, err := windows.UTF16PtrFromString(p.args[0])
	if err != nil {
		return -3
	}
	command, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(p.args))
	if err != nil {
		return -3
	}
	directory, err := windows.UTF16PtrFromString(p.dir)
	if err != nil {
		return -3
	}
	var env []uint16
	for _, entry := range p.env {
		value, err := windows.UTF16FromString(entry)
		if err != nil {
			return -3
		}
		env = append(env, value...)
	}
	// Windows requires a UTF-16 environment block to end with a double NUL.
	env = append(env, 0)
	if len(p.env) == 0 {
		env = append(env, 0)
	}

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

	// The child inherits only the output pipe and a NUL input, listed explicitly.
	reader, writer, err := os.Pipe()
	if err != nil {
		return -3
	}
	defer reader.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		writer.Close()
		return -3
	}
	defer null.Close()
	inherited := []windows.Handle{windows.Handle(writer.Fd()), windows.Handle(null.Fd())}
	for _, handle := range inherited {
		if windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT) != nil {
			writer.Close()
			return -3
		}
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		writer.Close()
		return -3
	}
	defer attributes.Delete()
	if attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])) != nil {
		writer.Close()
		return -3
	}
	startup := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})), Flags: windows.STARTF_USESTDHANDLES,
			StdInput: inherited[1], StdOutput: inherited[0], StdErr: inherited[0],
		},
		ProcThreadAttributeList: attributes.List(),
	}

	var info windows.ProcessInformation
	// Attach before the first instruction executes, so children cannot escape
	// job assignment between process creation and starting the task.
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT)
	err = windows.CreateProcess(app, command, nil, nil, true, flags, &env[0], directory, &startup.StartupInfo, &info)
	writer.Close()
	if err != nil {
		return -3
	}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		buf := make([]byte, 32<<10)
		for {
			n, err := reader.Read(buf)
			_, _ = output.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	defer windows.CloseHandle(info.Thread)
	defer windows.CloseHandle(info.Process)
	if err := windows.AssignProcessToJobObject(job, info.Process); err != nil {
		_ = windows.TerminateProcess(info.Process, 1)
		return -3
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		return -3
	}
	for ctx.Err() == nil {
		status, err := windows.WaitForSingleObject(info.Process, 250)
		if err != nil {
			_ = windows.TerminateJobObject(job, 1)
			return -3
		}
		if status == windows.WAIT_OBJECT_0 {
			// End descendants so the output pipe closes.
			_ = windows.TerminateJobObject(job, 0)
			<-copied
			var code uint32
			if windows.GetExitCodeProcess(info.Process, &code) != nil {
				return -3
			}
			return int32(min(code, 255))
		}
	}
	_ = windows.TerminateJobObject(job, 1)
	<-copied
	return -1
}
