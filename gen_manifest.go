//go:build ignore

// gen_manifest.go — gera o manifest.json do Ecos Patcher.
//
// Uso (a partir da pasta que contém este arquivo):
//
//	go run gen_manifest.go
//	go run gen_manifest.go -root ./release -out manifest.json
//
// Estrutura esperada em -root:
//
//	Files/                (todos os arquivos do jogo; .tmp são ignorados)
//	Linux/EcosPatcher
//	Windows/EcosPatcher.exe
//	Mac/EcosPatcher
//
// O manifesto é gravado de forma atômica (manifest.json.tmp -> manifest.json).
// Os caminhos remotos dos binários do patcher são fixos:
//
//	patcher/linux/EcosPatcher
//	patcher/windows/EcosPatcher.exe
//	patcher/mac/EcosPatcher
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	manifestVersion  = 1
	manifestFileName = "manifest.json"
	maxArtifactSize  = int64(64 << 30) // mesmo limite do patcher: 64 GiB

	remoteLinuxPatcher   = "patcher/linux/EcosPatcher"
	remoteWindowsPatcher = "patcher/windows/EcosPatcher.exe"
	remoteMacPatcher     = "patcher/mac/EcosPatcher"
)

type Manifest struct {
	Version     int             `json:"version"`
	GeneratedAt string          `json:"generated_at"`
	Files       []ManifestFile  `json:"files"`
	Patcher     PatcherManifest `json:"patcher"`
}

type ManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type PatcherManifest struct {
	Linux   PatcherBinary `json:"linux"`
	Windows PatcherBinary `json:"windows"`
	Mac     PatcherBinary `json:"mac"`
}

type PatcherBinary struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func main() {
	rootFlag := flag.String("root", ".", "pasta que contém Files/, Linux/, Windows/ e Mac/")
	outFlag := flag.String("out", manifestFileName, "arquivo de saída (relativo a -root, ou absoluto)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Uso: go run gen_manifest.go [-root PASTA] [-out ARQUIVO]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	if err := generate(*rootFlag, *outFlag, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "\nERRO: %v\n", err)
		os.Exit(1)
	}
}

func generate(root, out string, logw io.Writer) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolver -root: %w", err)
	}
	if info, err := os.Stat(absRoot); err != nil {
		return fmt.Errorf("acessar -root (%s): %w", absRoot, err)
	} else if !info.IsDir() {
		return fmt.Errorf("-root não é uma pasta: %s", absRoot)
	}

	filesDir := filepath.Join(absRoot, "Files")
	if info, err := os.Stat(filesDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("pasta Files/ não encontrada em %s", absRoot)
		}
		return fmt.Errorf("acessar Files/: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("Files/ não é uma pasta: %s", filesDir)
	}

	files, err := scanGameFiles(filesDir)
	if err != nil {
		return err
	}

	patcher, err := scanPatchers(absRoot)
	if err != nil {
		return err
	}

	manifest := Manifest{
		Version:     manifestVersion,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Files:       files,
		Patcher:     patcher,
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("serializar manifesto: %w", err)
	}
	data = append(data, '\n')

	outPath := out
	if outPath == "" {
		return errors.New("-out não pode ser vazio")
	}
	if !filepath.IsAbs(outPath) {
		outPath = filepath.Join(absRoot, outPath)
	}
	outPath = filepath.Clean(outPath)

	outDir := filepath.Dir(outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("criar pasta de saída (%s): %w", outDir, err)
	}

	tmpPath := outPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return fmt.Errorf("gravar manifesto temporário: %w", err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("renomear manifesto: %w", err)
	}

	var totalBytes int64
	for _, f := range files {
		totalBytes += f.Size
	}

	fmt.Fprintf(logw, "Manifesto gerado: %s\n", outPath)
	fmt.Fprintf(logw, "  Files/    : %s (%s)\n", countNoun(len(files), "arquivo", "arquivos"), formatBytes(totalBytes))
	fmt.Fprintf(logw, "  patcher   : linux=%d B (%s...), windows=%d B (%s...), mac=%d B (%s...)\n",
		patcher.Linux.Size, shortSHA(patcher.Linux.SHA256),
		patcher.Windows.Size, shortSHA(patcher.Windows.SHA256),
		patcher.Mac.Size, shortSHA(patcher.Mac.SHA256),
	)
	return nil
}

// scanGameFiles percorre Files/ em ordem, ignorando qualquer arquivo ou pasta
// cujo nome termine em .tmp (sem diferenciar maiúsculas/minúsculas).
func scanGameFiles(filesDir string) ([]ManifestFile, error) {
	files := make([]ManifestFile, 0)
	seen := make(map[string]string)

	err := filepath.WalkDir(filesDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == filesDir {
			return nil
		}

		name := d.Name()
		if strings.HasSuffix(strings.ToLower(name), ".tmp") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(filesDir, fullPath)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("link simbólico não é permitido em Files/: %s", rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("arquivo não regular em Files/: %s", rel)
		}
		if err := validatePortableRelPath(rel); err != nil {
			return fmt.Errorf("arquivo %q em Files/: %w", rel, err)
		}

		key := strings.ToLower(rel)
		if previous, exists := seen[key]; exists {
			return fmt.Errorf("conflito de maiúsculas/minúsculas em Files/: %q e %q", previous, rel)
		}

		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("ler informações de %s: %w", rel, err)
		}
		if info.Size() > maxArtifactSize {
			return fmt.Errorf("arquivo grande demais em Files/: %s (%d bytes; limite %d)", rel, info.Size(), maxArtifactSize)
		}

		sum, err := hashFileHex(fullPath)
		if err != nil {
			return fmt.Errorf("calcular SHA-256 de %s: %w", rel, err)
		}

		seen[key] = rel
		files = append(files, ManifestFile{Path: rel, Size: info.Size(), SHA256: sum})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("varrer Files/: %w", err)
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})
	return files, nil
}

func scanPatchers(root string) (PatcherManifest, error) {
	targets := []struct {
		key    string
		local  string
		remote string
	}{
		{key: "linux", local: filepath.Join("Linux", "EcosPatcher"), remote: remoteLinuxPatcher},
		{key: "windows", local: filepath.Join("Windows", "EcosPatcher.exe"), remote: remoteWindowsPatcher},
		{key: "mac", local: filepath.Join("Mac", "EcosPatcher"), remote: remoteMacPatcher},
	}

	found := make(map[string]PatcherBinary, len(targets))
	for _, target := range targets {
		fullPath := filepath.Join(root, target.local)
		binary, err := inspectPatcher(fullPath, target.remote)
		if err != nil {
			return PatcherManifest{}, fmt.Errorf("patcher %s (%s): %w", target.key, filepath.ToSlash(target.local), err)
		}
		found[target.key] = binary
	}

	return PatcherManifest{
		Linux:   found["linux"],
		Windows: found["windows"],
		Mac:     found["mac"],
	}, nil
}

func inspectPatcher(localPath, remotePath string) (PatcherBinary, error) {
	info, err := os.Stat(localPath)
	if errors.Is(err, fs.ErrNotExist) {
		return PatcherBinary{}, fmt.Errorf("binário não encontrado em %s (compile o patcher antes de gerar o manifesto)", localPath)
	}
	if err != nil {
		return PatcherBinary{}, fmt.Errorf("acessar %s: %w", localPath, err)
	}
	if !info.Mode().IsRegular() {
		return PatcherBinary{}, fmt.Errorf("não é um arquivo regular: %s", localPath)
	}
	if info.Size() <= 0 || info.Size() > maxArtifactSize {
		return PatcherBinary{}, fmt.Errorf("tamanho inválido (%d bytes): %s", info.Size(), localPath)
	}
	if err := validatePortableRelPath(remotePath); err != nil {
		return PatcherBinary{}, fmt.Errorf("caminho remoto inválido: %w", err)
	}

	sum, err := hashFileHex(localPath)
	if err != nil {
		return PatcherBinary{}, fmt.Errorf("calcular SHA-256: %w", err)
	}
	return PatcherBinary{Path: remotePath, Size: info.Size(), SHA256: sum}, nil
}

func hashFileHex(filename string) (string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	buffer := make([]byte, 128*1024)
	if _, err := io.CopyBuffer(hasher, f, buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// validatePortableRelPath é idêntica à validação do patcher: apenas caminhos
// relativos com '/', seguros no Linux, no macOS e no Windows.
func validatePortableRelPath(p string) error {
	if p == "" {
		return errors.New("caminho vazio")
	}
	if !utf8.ValidString(p) {
		return errors.New("caminho não é UTF-8 válido")
	}
	if strings.ContainsRune(p, '\\') {
		return errors.New("use '/' como separador; barra invertida não é permitida")
	}
	if p == "." || !fs.ValidPath(p) {
		return errors.New("caminho relativo inválido (não use '.', '..', barras iniciais/finais ou duplicadas)")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return errors.New("o caminho contém caractere de controle")
		}
	}
	for _, segment := range strings.Split(p, "/") {
		if strings.ContainsAny(segment, `<>:"|?*`) {
			return fmt.Errorf("o segmento %q contém caractere não permitido em todos os sistemas (<>:\"|?*)", segment)
		}
		if strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
			return fmt.Errorf("o segmento %q não pode terminar com ponto ou espaço", segment)
		}
		base := segment
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if isWindowsReservedName(base) {
			return fmt.Errorf("o segmento %q usa um nome reservado do Windows", segment)
		}
	}
	return nil
}

func isWindowsReservedName(base string) bool {
	upper := strings.ToUpper(base)
	switch upper {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		return upper[3] >= '1' && upper[3] <= '9'
	}
	return false
}

func shortSHA(sum string) string {
	if len(sum) > 12 {
		return sum[:12]
	}
	return sum
}

func countNoun(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func formatBytes(n int64) string {
	if n < 0 {
		return "0 B"
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	value := float64(n)
	for i, unit := range units {
		value /= 1024
		if value < 1024 || i == len(units)-1 {
			text := fmt.Sprintf("%.1f", value)
			text = strings.Replace(text, ".", ",", 1)
			return text + " " + unit
		}
	}
	return fmt.Sprintf("%d B", n)
}
