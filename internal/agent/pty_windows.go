//go:build windows

package agent

import (
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ptyProc is a Windows ConPTY pseudo console (Windows 10 1809+ / Server 2019+).
type ptyProc struct {
	hpc       windows.Handle
	inW, outR *os.File
	proc      windows.Handle
	thread    windows.Handle
	once      sync.Once
}

func startPTY(argv []string, env []string, cols, rows int) (*ptyProc, error) {
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return nil, err
	}
	var hpc windows.Handle
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(size, inR, outW, 0, &hpc); err != nil {
		return nil, err
	}
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, unsafe.Pointer(hpc), unsafe.Sizeof(hpc)); err != nil {
		return nil, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags |= windows.STARTF_USESTDHANDLES

	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = syscall.EscapeArg(a)
	}
	cmdline, _ := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	var envBlock *uint16
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT)
	if len(env) > 0 {
		full := append(os.Environ(), env...)
		var b []uint16
		for _, e := range full {
			u, _ := windows.UTF16FromString(e)
			b = append(b, u...)
		}
		b = append(b, 0)
		envBlock = &b[0]
		flags |= windows.CREATE_UNICODE_ENVIRONMENT
	}
	dir, _ := windows.UTF16PtrFromString(os.Getenv("SystemDrive") + `\`)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmdline, nil, nil, false, flags, envBlock, dir, &si.StartupInfo, &pi); err != nil {
		windows.ClosePseudoConsole(hpc)
		return nil, err
	}
	return &ptyProc{
		hpc:    hpc,
		inW:    os.NewFile(uintptr(inW), "pty-in"),
		outR:   os.NewFile(uintptr(outR), "pty-out"),
		proc:   pi.Process,
		thread: pi.Thread,
	}, nil
}

func (p *ptyProc) Read(b []byte) (int, error)  { return p.outR.Read(b) }
func (p *ptyProc) Write(b []byte) (int, error) { return p.inW.Write(b) }
func (p *ptyProc) Resize(cols, rows int) {
	windows.ResizePseudoConsole(p.hpc, windows.Coord{X: int16(cols), Y: int16(rows)})
}
func (p *ptyProc) Close() error {
	p.once.Do(func() {
		windows.TerminateProcess(p.proc, 1)
		windows.ClosePseudoConsole(p.hpc)
		p.inW.Close()
		p.outR.Close()
	})
	return nil
}
func (p *ptyProc) Wait() int {
	windows.WaitForSingleObject(p.proc, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(p.proc, &code)
	windows.CloseHandle(p.proc)
	windows.CloseHandle(p.thread)
	return int(code)
}
