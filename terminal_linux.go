//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	envInTerminal  = "ECOS_PATCHER_IN_TERMINAL"
	envNoTerminal  = "ECOS_PATCHER_NO_TERMINAL"
	envInTerminalV = "1"
)

// linuxTerminalCandidates lista emuladores conhecidos e os argumentos que
// precedem o comando a executar. O primeiro que existir no PATH é usado.
var linuxTerminalCandidates = []struct {
	binary string
	prefix []string
}{
	{"x-terminal-emulator", []string{"-e"}},
	{"gnome-terminal", []string{"--"}},
	{"konsole", []string{"-e"}},
	{"xfce4-terminal", []string{"-x"}},
	{"mate-terminal", []string{"-x"}},
	{"kgx", []string{"--"}},
	{"ptyxis", []string{"--"}},
	{"lxterminal", []string{"-e"}},
	{"qterminal", []string{"-e"}},
	{"tilix", []string{"-e"}},
	{"terminator", []string{"-x"}},
	{"kitty", nil},
	{"alacritty", []string{"-e"}},
	{"wezterm", []string{"start", "--"}},
	{"foot", nil},
	{"xterm", []string{"-e"}},
}

// isTerminal usa a ioctl TCGETS, que só tem sucesso quando o file descriptor
// aponta para um terminal de verdade (e não para /dev/null, pipe ou arquivo).
func isTerminal(fd uintptr) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		fd,
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&termios)),
	)
	return errno == 0
}

// relaunchInTerminal resolve o problema do duplo clique no Linux: o gerenciador
// de arquivos executa o binário sem terminal, então o patcher detecta a ausência
// de TTY e se reabre dentro de um emulador de terminal gráfico.
//
// Retorna true quando uma nova instância foi iniciada no terminal (o processo
// atual deve encerrar). Retorna false quando já existe um terminal, quando não
// há sessão gráfica, quando está desativado por ambiente ou quando nenhum
// emulador foi encontrado — nesses casos o fluxo normal continua.
//
// Para scripts/automação: ECOS_PATCHER_NO_TERMINAL=1 desativa a reabertura.
func relaunchInTerminal() bool {
	if os.Getenv(envInTerminal) == envInTerminalV || os.Getenv(envNoTerminal) != "" {
		return false
	}

	// Já estamos em um terminal (ou com stdin/stdout/stderr ligados a um)?
	if isTerminal(os.Stdin.Fd()) || isTerminal(os.Stdout.Fd()) || isTerminal(os.Stderr.Fd()) {
		return false
	}

	// Sem sessão gráfica não há como abrir janela de terminal.
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}

	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		return false
	}
	exeDir := filepath.Dir(exePath)

	// A flag evita recursão caso o emulador não propague o TTY corretamente.
	env := append(os.Environ(), envInTerminal+"="+envInTerminalV)

	for _, candidate := range linuxTerminalCandidates {
		terminalPath, err := exec.LookPath(candidate.binary)
		if err != nil {
			continue
		}

		args := make([]string, 0, len(candidate.prefix)+1+len(os.Args)-1)
		args = append(args, candidate.prefix...)
		args = append(args, exePath)
		args = append(args, os.Args[1:]...)

		cmd := exec.Command(terminalPath, args...)
		cmd.Dir = exeDir
		cmd.Env = env
		configureDetached(cmd)

		if err := cmd.Start(); err != nil {
			continue
		}
		_ = cmd.Process.Release()
		return true
	}
	return false
}
