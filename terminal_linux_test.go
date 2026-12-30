//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRelaunchInTerminalUsesAvailableEmulator(t *testing.T) {
	// O teste simula o duplo clique: sem TTY, com sessão gráfica e um
	// emulador falso no PATH. Se o próprio `go test` estiver ligado a um TTY,
	// não é possível simular esse cenário com segurança.
	if isTerminal(os.Stdin.Fd()) || isTerminal(os.Stdout.Fd()) || isTerminal(os.Stderr.Fd()) {
		t.Skip("teste requer stdin/stdout/stderr sem TTY")
	}

	binDir := t.TempDir()
	outFile := filepath.Join(t.TempDir(), "args.txt")
	fakeTerminal := filepath.Join(binDir, "x-terminal-emulator")
	script := `#!/bin/sh
for arg in "$@"; do
    printf '%s\n' "$arg"
done > "$FAKE_TERM_OUT"
`
	if err := os.WriteFile(fakeTerminal, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", binDir)
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv(envInTerminal, "")
	t.Setenv(envNoTerminal, "")
	t.Setenv("FAKE_TERM_OUT", outFile)

	if !relaunchInTerminal() {
		t.Fatal("relaunchInTerminal deveria ter encontrado o x-terminal-emulator falso")
	}

	var data []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		data, err = os.ReadFile(outFile)
		if err == nil && len(data) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(data) == 0 {
		t.Fatal("o terminal falso não registrou os argumentos")
	}

	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) < 2 || lines[0] != "-e" {
		t.Fatalf("argumentos inesperados para o terminal: %q", lines)
	}
	exePath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exePath, _ = filepath.Abs(exePath)
	if filepath.Clean(lines[1]) != filepath.Clean(exePath) {
		t.Fatalf("executável passado ao terminal = %q; esperado %q", lines[1], exePath)
	}
}

func TestRelaunchInTerminalHonorsEnvironment(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "já está no terminal",
			env:  map[string]string{envInTerminal: "1", "DISPLAY": ":99"},
		},
		{
			name: "desativado para scripts",
			env:  map[string]string{envNoTerminal: "1", "DISPLAY": ":99"},
		},
		{
			name: "sem sessão gráfica",
			env:  map[string]string{envInTerminal: "", envNoTerminal: "", "DISPLAY": "", "WAYLAND_DISPLAY": ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if relaunchInTerminal() {
				t.Fatal("relaunchInTerminal deveria retornar false")
			}
		})
	}
}
