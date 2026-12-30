//go:build !linux

package main

// relaunchInTerminal é exclusivo do Linux: no Windows um executável de console
// já abre uma janela de console ao receber duplo clique, e no macOS o Terminal
// abre o executável automaticamente.
func relaunchInTerminal() bool {
	return false
}
