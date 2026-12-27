package terminal

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// drainTime is how long the console may take to hand over its last output.
const drainTime = 2 * time.Second

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	createPseudoConsole   = kernel32.NewProc("CreatePseudoConsole")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

// winShell runs in a pseudo console (ConPTY, Windows 10 1809 and later).
type winShell struct {
	in, out *os.File // our ends: what is typed, what is shown

	mu      sync.Mutex
	console windows.Handle // 0 once closed
	process windows.Handle // 0 once waited for
}

// shell prefers PowerShell. SHELL is not asked: Git Bash sets it to a path
// that only exists there, and "bash" would start WSL.
func (m *Manager) shell() (string, error) {
	if createPseudoConsole.Find() != nil {
		return "", ErrUnsupported
	}
	for _, s := range []string{m.Shell, "pwsh.exe", "powershell.exe", os.Getenv("COMSPEC"), "cmd.exe"} {
		if s == "" {
			continue
		}
		if p, err := exec.LookPath(s); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no shell found")
}

func coord(w window) windows.Coord { return windows.Coord{X: int16(w.cols), Y: int16(w.rows)} }

// environment is env as CreateProcess wants it.
func environment(env []string) []uint16 {
	var b []uint16
	for _, kv := range env {
		if kv != "" && !strings.ContainsRune(kv, 0) {
			b = append(append(b, utf16.Encode([]rune(kv))...), 0)
		}
	}
	return append(b, 0)
}

func start(sh, dir string, env []string, w window) (_ shell, err error) {
	var inRead, inWrite, outRead, outWrite, console windows.Handle
	defer func() {
		// The console has its own copies of these two.
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(outWrite)
		if err != nil {
			_ = windows.CloseHandle(outRead) // first: closing the console waits for its output to go
			_ = windows.CloseHandle(inWrite)
			if console != 0 {
				windows.ClosePseudoConsole(console)
			}
		}
	}()
	if err = windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, err
	}
	if err = windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		return nil, err
	}
	if err = windows.CreatePseudoConsole(coord(w), inRead, outWrite, 0, &console); err != nil {
		return nil, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// The value is the handle itself, not a pointer to it.
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&console)), unsafe.Sizeof(console)); err != nil {
		return nil, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES // none, or the shell would write to a log file this process writes to

	args := []string{sh}
	if l := strings.ToLower(sh); strings.HasSuffix(l, "powershell.exe") || strings.HasSuffix(l, "pwsh.exe") {
		args = append(args, "-NoLogo")
	}
	app, err := windows.UTF16PtrFromString(sh)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return nil, err
	}
	var cwd *uint16
	if dir != "" {
		if cwd, err = windows.UTF16PtrFromString(dir); err != nil {
			return nil, err
		}
	}
	// The menu starts the gateway in a process group of its own, which turns
	// Ctrl+C off for it and everything it starts. Shells need it.
	_, _, _ = setConsoleCtrlHandler.Call(0, 0)
	var pi windows.ProcessInformation
	if err = windows.CreateProcess(app, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
		&environment(env)[0], cwd, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	return &winShell{in: os.NewFile(uintptr(inWrite), "conin"), out: os.NewFile(uintptr(outRead), "conout"),
		console: console, process: pi.Process}, nil
}

func (s *winShell) Read(b []byte) (int, error)  { return s.out.Read(b) }
func (s *winShell) Write(b []byte) (int, error) { return s.in.Write(b) }

func (s *winShell) resize(w window) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.console == 0 {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(s.console, coord(w))
}

// hangup closes the console, which ends what runs in it. It can take until all
// output has been read, so nobody waits for it.
func (s *winShell) hangup() {
	s.mu.Lock()
	c := s.console
	s.console = 0
	s.mu.Unlock()
	if c != 0 {
		go windows.ClosePseudoConsole(c)
	}
}

// wait closes the console after the shell: only then does the output end.
func (s *winShell) wait() int {
	_, _ = windows.WaitForSingleObject(s.process, windows.INFINITE)
	var code uint32
	_ = windows.GetExitCodeProcess(s.process, &code)
	s.mu.Lock()
	_ = windows.CloseHandle(s.process)
	s.process = 0
	s.mu.Unlock()
	s.hangup()
	return int(int32(code))
}

func (s *winShell) end(force bool) {
	s.hangup()
	if !force {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.process != 0 {
		_ = windows.TerminateProcess(s.process, 1)
	}
}

// close does not wait either: a read may still be going on.
func (s *winShell) close() {
	go func() { _ = s.in.Close(); _ = s.out.Close() }()
}

// readsSecret is unknown here.
func (s *winShell) readsSecret() bool { return false }
