//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// enableVirtualTerminal liga o processamento de sequencias ANSI no console
// classico do Windows (Windows 10+). Em Windows Terminal / ConPTY normalmente
// ja vem habilitado; a chamada e inofensiva nesses casos.
func enableVirtualTerminal() {
	const enableVirtualTerminalProcessing = 0x0004

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode := kernel32.NewProc("GetConsoleMode")
	setConsoleMode := kernel32.NewProc("SetConsoleMode")

	// UTF-8 (65001) para as molduras Unicode e acentos aparecerem corretamente
	// tambem no cmd.exe classico, que por padrao usa a code page OEM.
	const utf8CodePage = 65001
	setConsoleOutputCP := kernel32.NewProc("SetConsoleOutputCP")
	_, _, _ = setConsoleOutputCP.Call(utf8CodePage)

	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		var mode uint32
		handle := f.Fd()
		ok, _, _ := getConsoleMode.Call(handle, uintptr(unsafe.Pointer(&mode)))
		if ok != 0 {
			_, _, _ = setConsoleMode.Call(handle, uintptr(mode|enableVirtualTerminalProcessing))
		}
	}
}

// configureDetached inicia o TazUOLauncher sem console proprio e em um novo
// grupo de processos, para que o fechamento do patcher nao o encerre.
func configureDetached(cmd *exec.Cmd) {
	const (
		createNewProcessGroup = 0x00000200
		detachedProcess       = 0x00000008
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup | detachedProcess,
	}
}
