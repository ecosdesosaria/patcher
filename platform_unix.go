//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// enableVirtualTerminal e um no-op: Linux e macOS ja interpretam ANSI.
func enableVirtualTerminal() {}

// configureDetached cria uma nova sessao (setsid). Sem terminal de controle e
// com stdio em /dev/null, o cliente continua rodando depois que o patcher sai.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
