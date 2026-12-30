package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ============================================================================
//  CONFIGURAÇÃO RÁPIDA
// ============================================================================

const (
	// EDITE AQUI: URL pública do bucket R2 (sem a barra final).
	// Esta URL é uso interno do patcher: não aparece no cabeçalho nem nas
	// mensagens de erro exibidas ao jogador.
	baseURL = "https://pub-1f2ac98ec225422cad7b4b194c687a9d.r2.dev"

	// Pasta no bucket que espelha a pasta local Files/.
	// Ex.: baseURL + "/Files/map0.mul". Use "" para publicar o conteúdo
	// de Files/ diretamente na raiz do bucket.
	remoteFilesPrefix = "Files"

	// Divulgação do shard (aparece no cabeçalho e na caixa de erro).
	siteURL  = "https://ecosdesosaria.com"
	xmppRoom = "xmpp:ecosdesosaria@conference.isacloud.cc?join"

	patcherVersion = "1.0.4"
	manifestName   = "manifest.json"
)

const (
	maxDownloadAttempts = 3
	manifestTimeout     = 15 * time.Second
	maxManifestBytes    = int64(8 << 20)  // 8 MiB
	maxArtifactSize     = int64(64 << 30) // 64 GiB por arquivo
	maxTotalDownload    = int64(1) << 50  // 1 PiB por execução
)

const userAgent = "EcosPatcher/" + patcherVersion

// ============================================================================
//  MANIFESTO
// ============================================================================

type Manifest struct {
	Version     int             `json:"version"`
	GeneratedAt string          `json:"generated_at,omitempty"`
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

func (p *PatcherManifest) forPlatform(goos string) (*PatcherBinary, error) {
	switch goos {
	case "linux":
		return &p.Linux, nil
	case "windows":
		return &p.Windows, nil
	case "darwin":
		return &p.Mac, nil
	default:
		return nil, fmt.Errorf("plataforma sem binário no manifesto: %s", goos)
	}
}

func (m *Manifest) validate() error {
	if m.Version != 1 {
		return fmt.Errorf("versão de manifesto não suportada: %d (esperado: 1)", m.Version)
	}
	if m.GeneratedAt != "" {
		if _, err := time.Parse(time.RFC3339, m.GeneratedAt); err != nil {
			return fmt.Errorf("generated_at inválido: %w", err)
		}
	}
	if m.Files == nil {
		return errors.New("campo obrigatório 'files' ausente")
	}

	seen := make(map[string]string, len(m.Files))
	for i := range m.Files {
		entry := &m.Files[i]
		if err := validatePortableRelPath(entry.Path); err != nil {
			return fmt.Errorf("files[%d].path inválido: %w", i, err)
		}
		// O download usa <destino>.tmp como arquivo temporário; um arquivo do
		// manifesto com esse sufixo poderia colidir/remover outro arquivo válido.
		if strings.HasSuffix(strings.ToLower(entry.Path), ".tmp") {
			return fmt.Errorf("files[%d].path inválido: o sufixo .tmp é reservado para downloads", i)
		}
		key := strings.ToLower(entry.Path)
		if previous, exists := seen[key]; exists {
			return fmt.Errorf("caminhos duplicados no manifesto: %q e %q", previous, entry.Path)
		}
		seen[key] = entry.Path

		if entry.Size < 0 || entry.Size > maxArtifactSize {
			return fmt.Errorf("files[%d].size inválido: %d", i, entry.Size)
		}
		sum, err := normalizeSHA256(entry.SHA256)
		if err != nil {
			return fmt.Errorf("files[%d].sha256 inválido: %w", i, err)
		}
		entry.SHA256 = sum
	}

	if err := validatePatcherBinary("linux", &m.Patcher.Linux); err != nil {
		return err
	}
	if err := validatePatcherBinary("windows", &m.Patcher.Windows); err != nil {
		return err
	}
	if err := validatePatcherBinary("mac", &m.Patcher.Mac); err != nil {
		return err
	}
	return nil
}

func validatePatcherBinary(name string, binary *PatcherBinary) error {
	if err := validatePortableRelPath(binary.Path); err != nil {
		return fmt.Errorf("patcher.%s.path inválido: %w", name, err)
	}
	if binary.Size <= 0 || binary.Size > maxArtifactSize {
		return fmt.Errorf("patcher.%s.size inválido: %d", name, binary.Size)
	}
	sum, err := normalizeSHA256(binary.SHA256)
	if err != nil {
		return fmt.Errorf("patcher.%s.sha256 inválido: %w", name, err)
	}
	binary.SHA256 = sum
	return nil
}

func normalizeSHA256(value string) (string, error) {
	if len(value) != 64 {
		return "", fmt.Errorf("deve ter 64 caracteres hexadecimais (tem %d)", len(value))
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", errors.New("deve conter apenas caracteres hexadecimais")
	}
	return strings.ToLower(value), nil
}

// ============================================================================
//  INSTALAÇÃO LOCAL
// ============================================================================

type installInfo struct {
	exePath      string
	exeDir       string
	root         string
	filesDir     string
	launcherPath string
	platformKey  string // linux | windows | mac
}

type bannerInfo struct {
	platform string
	root     string
}

// app reune o estado usado nas etapas de rede.
type app struct {
	out      io.Writer
	client   *http.Client
	baseURL  string
	info     *installInfo
	manifest *Manifest
}

var errPatcherRestarted = errors.New("patcher reiniciado")

func main() {
	// No Linux, duplo clique em um executável não abre terminal. Se o patcher
	// foi iniciado sem TTY em uma sessão gráfica, ele se reabre dentro de um
	// emulador de terminal e encerra este processo sem interface.
	if relaunchInTerminal() {
		return
	}

	enableVirtualTerminal()

	if err := run(); err != nil {
		if errors.Is(err, errPatcherRestarted) {
			return
		}
		renderFatal(os.Stdout, err)
		waitForEnter(os.Stdin)
		os.Exit(1)
	}
}

func run() error {
	out := os.Stdout
	clearScreen(out)

	info, infoErr := detectInstallation()
	banner := bannerInfo{
		platform: runtime.GOOS + "/" + runtime.GOARCH,
		root:     "(não identificada)",
	}
	if info != nil {
		banner.root = info.root
	}
	printBanner(out, banner)
	if infoErr != nil {
		return infoErr
	}

	// No Windows, um ".old" da atualização anterior pode continuar bloqueado
	// por alguns instantes enquanto a instância antiga termina de sair.
	scheduleOldCleanup(info.exePath)

	normalizedBase, err := normalizeBaseURL(baseURL)
	if err != nil {
		return fmt.Errorf("URL base inválida na constante baseURL: %w", err)
	}

	ctx := context.Background()
	client := newHTTPClient()
	defer client.CloseIdleConnections()

	printSection(out, 1, 4, "MANIFESTO REMOTO")
	manifestURL, err := manifestFetchURL(normalizedBase)
	if err != nil {
		return fmt.Errorf("montar URL do manifesto: %w", err)
	}
	manifest, err := fetchManifestWithRetry(ctx, client, out, manifestURL)
	if err != nil {
		return err
	}
	printManifestLoaded(out, manifest)

	a := &app{
		out:      out,
		client:   client,
		baseURL:  normalizedBase,
		info:     info,
		manifest: manifest,
	}

	printSection(out, 2, 4, "ATUALIZAÇÃO DO PATCHER")
	restarted, err := a.selfUpdate(ctx)
	if err != nil {
		return err
	}
	if restarted {
		return errPatcherRestarted
	}

	printSection(out, 3, 4, "ARQUIVOS DO JOGO (Files/)")
	if err := a.updateGameFiles(ctx); err != nil {
		return err
	}

	printSection(out, 4, 4, "INICIANDO O CLIENTE")
	printSuccessBox(out)
	time.Sleep(1 * time.Second)

	if err := launchDetached(info.launcherPath, info.exeDir); err != nil {
		return err
	}
	return nil
}

func detectInstallation() (*installInfo, error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("não foi possível localizar o executável do patcher: %w", err)
	}
	return inspectInstallation(exePath)
}

// inspectInstallation valida a árvore relativa ao executável informado.
// O patcher fica em <RAIZ>/<Linux|Windows|Mac>/EcosPatcher[.exe].
func inspectInstallation(rawExePath string) (*installInfo, error) {
	absExe, err := filepath.Abs(rawExePath)
	if err != nil {
		return nil, fmt.Errorf("resolver caminho do patcher: %w", err)
	}
	exePath, err := filepath.EvalSymlinks(absExe)
	if err != nil {
		return nil, fmt.Errorf("resolver links do patcher (%s): %w", absExe, err)
	}
	exeDir := filepath.Dir(exePath)

	platformKey, folderName, launcherName, err := platformDetails(runtime.GOOS)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(filepath.Base(exeDir), folderName) {
		return nil, fmt.Errorf(
			"posicione o patcher em <RAIZ>/%s/ (pasta atual: %s). Estrutura esperada: Files/, %s/ com o TazUOLauncher e o EcosPatcher",
			folderName, exeDir, folderName,
		)
	}

	root := filepath.Dir(exeDir)
	rootInfo, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("não foi possível acessar a pasta raiz %s: %w", root, err)
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("a raiz do jogo não é uma pasta: %s", root)
	}

	launcherPath := filepath.Join(exeDir, launcherName)
	if err := validateLauncherFile(launcherPath, launcherName); err != nil {
		return nil, err
	}

	filesDir := filepath.Join(root, "Files")
	filesInfo, err := os.Lstat(filesDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(filesDir, 0o755); err != nil {
			return nil, fmt.Errorf("criar a pasta Files/: %w", err)
		}
	case err != nil:
		return nil, fmt.Errorf("verificar a pasta Files/: %w", err)
	case filesInfo.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("a pasta Files/ não pode ser um link simbólico: %s", filesDir)
	case !filesInfo.IsDir():
		return nil, fmt.Errorf("Files/ existe, mas não é uma pasta: %s", filesDir)
	}

	return &installInfo{
		exePath:      exePath,
		exeDir:       exeDir,
		root:         root,
		filesDir:     filesDir,
		launcherPath: launcherPath,
		platformKey:  platformKey,
	}, nil
}

func platformDetails(goos string) (key, folder, launcher string, err error) {
	switch goos {
	case "linux":
		return "linux", "Linux", "TazUOLauncher", nil
	case "windows":
		return "windows", "Windows", "TazUOLauncher.exe", nil
	case "darwin":
		return "mac", "Mac", "TazUOLauncher", nil
	default:
		return "", "", "", fmt.Errorf("plataforma não suportada: %s", goos)
	}
}

// validateLauncherFile confirma que o launcher é um arquivo regular dentro da
// pasta esperada, sem seguir links simbólicos. É chamada na detecção da
// instalação e novamente imediatamente antes do exec.Command.
func validateLauncherFile(launcherPath, launcherName string) error {
	info, err := os.Lstat(launcherPath)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s não encontrado em %s. Mantenha o cliente TazUO junto do patcher", launcherName, filepath.Dir(launcherPath))
	}
	if err != nil {
		return fmt.Errorf("não foi possível verificar %s: %w", launcherPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s não pode ser um link simbólico: %s", launcherName, launcherPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s não é um arquivo executável válido: %s", launcherName, launcherPath)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s está sem permissão de execução. Rode: chmod +x %q", launcherName, launcherPath)
	}
	return nil
}

// scheduleOldCleanup tenta remover <patcher>.old. Se o arquivo ainda estiver
// travado pela instância antiga (Windows), continua tentando em segundo plano
// por alguns segundos, sem atrasar a inicialização.
func scheduleOldCleanup(exePath string) {
	oldPath := exePath + ".old"
	fi, err := os.Lstat(oldPath)
	if err != nil || fi.IsDir() {
		return
	}
	if err := os.Remove(oldPath); err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	}

	go func() {
		for i := 0; i < 30; i++ {
			time.Sleep(500 * time.Millisecond)
			fi, err := os.Lstat(oldPath)
			if errors.Is(err, fs.ErrNotExist) {
				return
			}
			if err != nil || fi.IsDir() {
				return
			}
			if err := os.Remove(oldPath); err == nil || errors.Is(err, fs.ErrNotExist) {
				return
			}
		}
	}()
}

// ============================================================================
//  AUTO-UPDATE DO PATCHER
// ============================================================================

func (a *app) selfUpdate(ctx context.Context) (bool, error) {
	target, err := a.manifest.Patcher.forPlatform(runtime.GOOS)
	if err != nil {
		return false, err
	}

	currentSHA, err := hashFileHex(a.info.exePath)
	if err != nil {
		return false, fmt.Errorf("ler o próprio executável: %w", err)
	}
	if strings.EqualFold(currentSHA, target.SHA256) {
		printOK(a.out, "O patcher já está na versão mais recente.")
		return false, nil
	}

	remoteURL, err := resolveURL(a.baseURL, target.Path)
	if err != nil {
		return false, fmt.Errorf("caminho remoto do patcher inválido: %w", err)
	}
	remoteURL = withContentCacheKey(remoteURL, target.SHA256)

	newPath := a.info.exePath + ".new"
	progressLabel := filepath.Base(a.info.exePath) + " (atualização)"
	printInfo(a.out, "Nova versão do patcher disponível (%s). Baixando...", formatBytes(target.Size))

	progress := newProgressRenderer(a.out)
	progress.render(0, progressLabel, 1, 1, true)

	spec := downloadSpec{
		url:     remoteURL,
		dest:    newPath,
		size:    target.Size,
		sha256:  target.SHA256,
		label:   "atualização do patcher",
		timeout: downloadTimeout(target.Size),
		progress: func(written int64) {
			progress.render(bytePercent(written, target.Size), progressLabel, 1, 1, false)
		},
	}
	if err := downloadWithRetry(ctx, a.client, a.out, spec); err != nil {
		return false, err
	}
	progress.render(100, progressLabel, 1, 1, true)
	progress.finish()

	if runtime.GOOS == "windows" {
		if err := installWindowsSelfUpdate(a.info.exePath, newPath); err != nil {
			return false, err
		}
	} else {
		if err := installUnixSelfUpdate(a.info.exePath, newPath); err != nil {
			return false, err
		}
	}

	printOK(a.out, "Patcher atualizado. Reiniciando...")
	if err := startRestartedPatcher(a.info); err != nil {
		return false, fmt.Errorf("o patcher foi atualizado, mas não foi possível reiniciá-lo automaticamente. Abra-o manualmente: %w", err)
	}
	return true, nil
}

// installUnixSelfUpdate troca o binário com rename atômico no mesmo sistema
// de arquivos. O executável antigo continua mapeado até o processo terminar.
func installUnixSelfUpdate(exePath, newPath string) error {
	if err := os.Chmod(newPath, 0o755); err != nil {
		return fmt.Errorf("dar permissão de execução ao novo patcher: %w", err)
	}
	if err := os.Rename(newPath, exePath); err != nil {
		return fmt.Errorf("substituir o patcher antigo: %w", err)
	}
	return nil
}

// installWindowsSelfUpdate usa o padrão .old -> .new: renomeia o executável em
// uso, coloca o novo no lugar e reinicia. Se a segunda troca falhar, tenta
// restaurar o binário antigo.
func installWindowsSelfUpdate(exePath, newPath string) error {
	oldPath := exePath + ".old"

	if fi, err := os.Lstat(oldPath); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("não foi possível atualizar: %s é uma pasta", oldPath)
		}
		if err := os.Remove(oldPath); err != nil {
			return fmt.Errorf("não foi possível remover %s (feche outras instâncias do patcher): %w", oldPath, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("verificar %s: %w", oldPath, err)
	}

	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("preparar a substituição do patcher: %w", err)
	}
	if err := os.Rename(newPath, exePath); err != nil {
		if rollbackErr := os.Rename(oldPath, exePath); rollbackErr != nil {
			return fmt.Errorf(
				"falha ao ativar o novo patcher (%v) e ao restaurar o antigo (%v). Renomeie %s para %s manualmente",
				err, rollbackErr, oldPath, exePath,
			)
		}
		return fmt.Errorf("falha ao ativar o novo patcher (o antigo foi restaurado): %w", err)
	}
	return nil
}

// startRestartedPatcher inicia a nova instância no mesmo console e deixa o
// processo antigo terminar em seguida.
func startRestartedPatcher(info *installInfo) error {
	cmd := exec.Command(info.exePath, os.Args[1:]...)
	cmd.Dir = info.exeDir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// ============================================================================
//  ARQUIVOS DO JOGO (Files/)
// ============================================================================

func (a *app) updateGameFiles(ctx context.Context) error {
	files := a.manifest.Files
	if len(files) == 0 {
		printOK(a.out, "O manifesto não lista arquivos de jogo. Nada a fazer em Files/.")
		return nil
	}

	printInfo(a.out, "Verificando %s em Files/...", countNoun(len(files), "arquivo", "arquivos"))

	plan := make([]ManifestFile, 0)
	var totalBytes int64
	upToDate := 0

	for i, entry := range files {
		drawVerifyLine(a.out, i+1, len(files), entry.Path)

		ok, err := localFileMatches(a.info.filesDir, entry)
		if err != nil {
			clearLine(a.out)
			return fmt.Errorf("verificar Files/%s: %w", entry.Path, err)
		}
		if ok {
			upToDate++
			continue
		}
		if entry.Size > maxTotalDownload-totalBytes {
			clearLine(a.out)
			return errors.New("o download pendente excede o limite total suportado")
		}
		totalBytes += entry.Size
		plan = append(plan, entry)
	}
	clearLine(a.out)

	if len(plan) == 0 {
		if len(files) == 1 {
			printOK(a.out, "Files/ está em dia: 1 arquivo verificado.")
		} else {
			printOK(a.out, "Files/ está em dia: %d arquivos verificados.", len(files))
		}
		return nil
	}

	if upToDate == 0 {
		printInfo(a.out, "Baixando %s (%s) para Files/...", countNoun(len(plan), "arquivo", "arquivos"), formatBytes(totalBytes))
	} else {
		printInfo(a.out, "%s OK. Baixando %s (%s) para Files/...",
			countNoun(upToDate, "arquivo", "arquivos"),
			countNoun(len(plan), "arquivo", "arquivos"),
			formatBytes(totalBytes),
		)
	}

	progress := newProgressRenderer(a.out)
	var completedBytes int64

	for i, entry := range plan {
		index := i + 1
		startPercent := overallPercent(completedBytes, totalBytes, i, len(plan))
		progress.render(startPercent, entry.Path, index, len(plan), true)

		onProgress := func(written int64) {
			percent := overallPercent(completedBytes+written, totalBytes, i, len(plan))
			progress.render(percent, entry.Path, index, len(plan), false)
		}
		if err := a.downloadGameFile(ctx, entry, onProgress); err != nil {
			return err
		}

		completedBytes += entry.Size
		if index == len(plan) {
			progress.render(100, entry.Path, index, len(plan), true)
			progress.finish()
		}
	}

	printOK(a.out, "Files/ atualizado com sucesso.")
	return nil
}

func (a *app) downloadGameFile(ctx context.Context, entry ManifestFile, onProgress func(int64)) error {
	targetPath, err := safeJoin(a.info.filesDir, entry.Path)
	if err != nil {
		return fmt.Errorf("caminho inválido em Files/: %w", err)
	}
	if err := checkSafeParentDirs(a.info.filesDir, entry.Path, true); err != nil {
		return fmt.Errorf("preparar Files/%s: %w", entry.Path, err)
	}

	objectPath, err := remoteFileObjectPath(entry.Path)
	if err != nil {
		return err
	}
	remoteURL, err := resolveURL(a.baseURL, objectPath)
	if err != nil {
		return fmt.Errorf("montar URL de Files/%s: %w", entry.Path, err)
	}
	remoteURL = withContentCacheKey(remoteURL, entry.SHA256)

	tmpPath := targetPath + ".tmp"
	spec := downloadSpec{
		url:      remoteURL,
		dest:     tmpPath,
		size:     entry.Size,
		sha256:   entry.SHA256,
		label:    "Files/" + entry.Path,
		timeout:  downloadTimeout(entry.Size),
		progress: onProgress,
	}
	if err := downloadWithRetry(ctx, a.client, a.out, spec); err != nil {
		return err
	}
	if err := finalizeDownload(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("instalar Files/%s: %w", entry.Path, err)
	}
	return nil
}

func remoteFileObjectPath(rel string) (string, error) {
	prefix := strings.Trim(remoteFilesPrefix, "/")
	if prefix == "" {
		return rel, nil
	}
	if err := validatePortableRelPath(prefix); err != nil {
		return "", fmt.Errorf("remoteFilesPrefix inválido: %w", err)
	}
	return path.Join(prefix, rel), nil
}

// localFileMatches nunca segue links simbólicos: se o próprio destino for um
// link, ele será substituído; se um diretório pai for um link, a operação é
// recusada para garantir que nada seja escrito fora de Files/.
func localFileMatches(filesDir string, entry ManifestFile) (bool, error) {
	if err := checkSafeParentDirs(filesDir, entry.Path, false); err != nil {
		return false, err
	}
	targetPath, err := safeJoin(filesDir, entry.Path)
	if err != nil {
		return false, err
	}

	info, err := os.Lstat(targetPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	if !info.Mode().IsRegular() {
		if info.IsDir() {
			return false, fmt.Errorf("o destino é uma pasta: %s", targetPath)
		}
		return false, fmt.Errorf("o destino não é um arquivo regular: %s", targetPath)
	}
	if info.Size() != entry.Size {
		return false, nil
	}

	sum, err := hashFileHex(targetPath)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(sum, entry.SHA256), nil
}

// finalizeDownload aplica permissão e renomeia o .tmp sobre o destino.
// Arquivos regulares são substituídos atomicamente (rename no mesmo diretório).
func finalizeDownload(tmpPath, targetPath string) error {
	info, err := os.Lstat(targetPath)
	if err == nil {
		switch {
		case info.IsDir():
			return errors.New("o destino é uma pasta")
		case info.Mode()&os.ModeSymlink != 0:
			if err := os.Remove(targetPath); err != nil {
				return fmt.Errorf("remover link simbólico do destino: %w", err)
			}
		case !info.Mode().IsRegular():
			return errors.New("o destino não é um arquivo regular")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("verificar destino: %w", err)
	}

	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return fmt.Errorf("ajustar permissões do arquivo: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("renomear arquivo temporário: %w", err)
	}
	return nil
}

// ============================================================================
//  CAMINHOS SEGUROS E VERIFICAÇÃO DE MANIFESTO
// ============================================================================

// validatePortableRelPath aceita apenas caminhos relativos, com '/', que sejam
// válidos no Linux, no macOS e no Windows. Isso impede travessia de diretórios,
// escapes de URL, unidades Windows e nomes reservados.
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

// safeJoin monta root/rel e confirma, como defesa extra, que o resultado está
// dentro de root.
func safeJoin(root, rel string) (string, error) {
	if err := validatePortableRelPath(rel); err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	check, err := filepath.Rel(root, full)
	if err != nil {
		return "", err
	}
	if check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) || filepath.IsAbs(check) {
		return "", fmt.Errorf("caminho escapa da pasta base: %q", rel)
	}
	return full, nil
}

// checkSafeParentDirs percorre os diretórios pais de rel dentro de root.
// Com create=true, cria os que faltam. Qualquer componente que seja link
// simbólico ou arquivo comum é recusado.
func checkSafeParentDirs(root, rel string, create bool) error {
	parts := strings.Split(rel, "/")
	if len(parts) <= 1 {
		return nil
	}
	current := root
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return nil
			}
			if err := os.Mkdir(current, 0o755); err != nil {
				if !errors.Is(err, fs.ErrExist) {
					return fmt.Errorf("criar subpasta %s: %w", current, err)
				}
				info, err = os.Lstat(current)
				if err != nil {
					return fmt.Errorf("verificar subpasta %s: %w", current, err)
				}
			} else {
				continue
			}
		} else if err != nil {
			return fmt.Errorf("verificar subpasta %s: %w", current, err)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("caminho inseguro em Files/ (link simbólico): %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("caminho em Files/ não é uma pasta: %s", current)
		}
	}
	return nil
}

// ============================================================================
//  REDE: MANIFESTO E DOWNLOADS COM RETENTATIVA
// ============================================================================

type downloadError struct {
	err       error
	retryable bool
}

func (e *downloadError) Error() string { return e.err.Error() }
func (e *downloadError) Unwrap() error { return e.err }

func retryableError(format string, args ...any) error {
	return &downloadError{err: fmt.Errorf(format, args...), retryable: true}
}

func permanentError(format string, args ...any) error {
	return &downloadError{err: fmt.Errorf(format, args...), retryable: false}
}

func isRetryable(err error) bool {
	var de *downloadError
	return errors.As(err, &de) && de.retryable
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return code >= 500 && code <= 599
}

func newHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           8,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  20 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 1 << 20, // 1 MiB
		// Verificação normal de certificados (sem InsecureSkipVerify) e piso TLS 1.2.
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Transport: transport,
		// Nunca seguir redirecionamentos: o endpoint é fixo e HTTPS. Um 3xx é
		// tratado como erro permanente, evitando downgrade para HTTP ou desvio
		// para outro host (inclusive em manifestos/binários).
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// redactPatchEndpoint remove a URL/host do bucket de patch de qualquer texto
// antes de ele ser exibido ao jogador (avisos de retentativa e caixa de erro).
// A constante baseURL continua no código, mas não é exposta na interface.
func redactPatchEndpoint(text string) string {
	const placeholder = "servidor-de-patch"
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		return text
	}
	text = strings.ReplaceAll(text, endpoint, placeholder)
	if parsed, err := url.Parse(endpoint); err == nil && parsed.Host != "" {
		text = strings.ReplaceAll(text, parsed.Host, placeholder)
	}
	return text
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("URL vazia")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" {
		return "", errors.New("use https:// (HTTP sem TLS não é permitido)")
	}
	if u.Host == "" {
		return "", errors.New("URL sem host")
	}
	if u.User != nil {
		return "", errors.New("a URL base não deve conter usuário/senha")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("a URL base não deve conter query string nem fragmento")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func resolveURL(base, rel string) (string, error) {
	if err := validatePortableRelPath(rel); err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" || u.Host == "" {
		return "", errors.New("URL base inválida (use https://)")
	}
	if u.User != nil {
		return "", errors.New("URL base não deve conter usuário/senha")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + rel
	u.RawPath = ""
	return u.String(), nil
}

func manifestFetchURL(base string) (string, error) {
	raw, err := resolveURL(base, manifestName)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("t", strconv.FormatInt(time.Now().UnixNano(), 10))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// withContentCacheKey adiciona o hash esperado como query string. Se o
// arquivo mudar no R2, a URL muda e o Cloudflare não entrega uma cópia antiga.
func withContentCacheKey(rawURL, sha string) string {
	if len(sha) < 16 {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("h", sha[:16])
	u.RawQuery = q.Encode()
	return u.String()
}

func fetchManifestWithRetry(ctx context.Context, client *http.Client, out io.Writer, requestURL string) (*Manifest, error) {
	var lastErr error

	for attempt := 1; attempt <= maxDownloadAttempts; attempt++ {
		manifest, err := fetchManifestAttempt(ctx, client, requestURL)
		if err == nil {
			return manifest, nil
		}
		lastErr = err

		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !isRetryable(err) {
			return nil, fmt.Errorf("falha ao baixar o manifesto: %w", err)
		}
		if attempt == maxDownloadAttempts {
			break
		}
		delay := retryDelay(attempt)
		printRetryNotice(out, manifestName, attempt, maxDownloadAttempts, err, delay)
		if err := sleepContext(ctx, delay); err != nil {
			return nil, err
		}
	}

	return nil, fmt.Errorf("falha ao baixar o manifesto após %d tentativas: %w", maxDownloadAttempts, lastErr)
}

func fetchManifestAttempt(ctx context.Context, client *http.Client, requestURL string) (*Manifest, error) {
	reqCtx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, permanentError("montar requisição: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		return nil, retryableError("requisição HTTP: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, permanentError("redirecionamento HTTP não permitido: %s", resp.Status)
		}
		if isRetryableStatus(resp.StatusCode) {
			return nil, retryableError("servidor respondeu %s", resp.Status)
		}
		return nil, permanentError("servidor respondeu %s", resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, retryableError("ler resposta: %w", err)
	}
	if int64(len(data)) > maxManifestBytes {
		return nil, permanentError("manifesto maior que o limite de %d MiB", maxManifestBytes>>20)
	}

	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, permanentError("manifesto JSON inválido: %w", err)
	}
	if err := manifest.validate(); err != nil {
		return nil, permanentError("manifesto inválido: %w", err)
	}
	return &manifest, nil
}

type downloadSpec struct {
	url      string
	dest     string
	size     int64
	sha256   string
	label    string
	timeout  time.Duration
	progress func(written int64)
}

func downloadWithRetry(ctx context.Context, client *http.Client, out io.Writer, spec downloadSpec) error {
	var lastErr error

	for attempt := 1; attempt <= maxDownloadAttempts; attempt++ {
		err := downloadAttempt(ctx, client, spec)
		if err == nil {
			return nil
		}
		lastErr = err

		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !isRetryable(err) {
			return fmt.Errorf("falha ao baixar %s: %w", spec.label, err)
		}
		if attempt == maxDownloadAttempts {
			break
		}
		delay := retryDelay(attempt)
		printRetryNotice(out, spec.label, attempt, maxDownloadAttempts, err, delay)
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
	}

	return fmt.Errorf("falha ao baixar %s após %d tentativas: %w", spec.label, maxDownloadAttempts, lastErr)
}

func downloadAttempt(ctx context.Context, client *http.Client, spec downloadSpec) error {
	reqCtx, cancel := context.WithTimeout(ctx, spec.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, spec.url, nil)
	if err != nil {
		return permanentError("montar requisição: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := client.Do(req)
	if err != nil {
		return retryableError("requisição HTTP: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return permanentError("redirecionamento HTTP não permitido: %s", resp.Status)
		}
		if isRetryableStatus(resp.StatusCode) {
			return retryableError("servidor respondeu %s", resp.Status)
		}
		return permanentError("servidor respondeu %s", resp.Status)
	}

	tmp, err := createFreshFile(spec.dest, 0o644)
	if err != nil {
		return permanentError("preparar arquivo temporário: %w", err)
	}
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(spec.dest)
		}
	}()

	hasher := sha256.New()
	buffer := make([]byte, 64*1024)
	var written int64

	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			if written+int64(n) > spec.size {
				return retryableError("arquivo remoto maior que o esperado (%d bytes)", spec.size)
			}
			if _, err := tmp.Write(buffer[:n]); err != nil {
				return permanentError("gravar arquivo temporário: %w", err)
			}
			_, _ = hasher.Write(buffer[:n])
			written += int64(n)
			if spec.progress != nil {
				spec.progress(written)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return retryableError("transferência interrompida: %w", readErr)
		}
	}

	if written != spec.size {
		return retryableError("tamanho divergente: recebido %d bytes, esperado %d", written, spec.size)
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(sum, spec.sha256) {
		return retryableError("SHA-256 divergente (recebido %s...)", sum[:12])
	}
	if err := tmp.Sync(); err != nil {
		return permanentError("sincronizar arquivo temporário: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return permanentError("finalizar arquivo temporário: %w", err)
	}
	ok = true
	return nil
}

// createFreshFile remove um temporário anterior (inclusive link simbólico) e
// cria um arquivo novo com O_EXCL.
func createFreshFile(dest string, perm os.FileMode) (*os.File, error) {
	if info, err := os.Lstat(dest); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("o caminho temporário é uma pasta: %s", dest)
		}
		if err := os.Remove(dest); err != nil {
			return nil, fmt.Errorf("remover temporário anterior (%s): %w", filepath.Base(dest), err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("verificar temporário (%s): %w", filepath.Base(dest), err)
	}

	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, fmt.Errorf("criar temporário (%s): %w", filepath.Base(dest), err)
	}
	return f, nil
}

func downloadTimeout(size int64) time.Duration {
	const (
		baseTimeout = 2 * time.Minute
		minRate     = int64(512 * 1024) // orcamento mínimo de 512 KiB/s
		maxTimeout  = 2 * time.Hour
	)
	seconds := size / minRate
	timeout := baseTimeout + time.Duration(seconds)*time.Second
	if timeout > maxTimeout {
		timeout = maxTimeout
	}
	return timeout
}

func retryDelay(failedAttempt int) time.Duration {
	return time.Duration(failedAttempt) * time.Second
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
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

// ============================================================================
//  LANÇAMENTO DO CLIENTE
// ============================================================================

// launchDetached inicia o TazUOLauncher sem prender o patcher ao processo filho.
// configureDetached() é específico de cada sistema (veja platform_*.go).
func launchDetached(launcherPath, workDir string) error {
	name := filepath.Base(launcherPath)
	// Revalida imediatamente antes do exec: o arquivo não pode ter virado um
	// symlink ou desaparecido entre a detecção da instalação e o lançamento.
	if err := validateLauncherFile(launcherPath, name); err != nil {
		return fmt.Errorf("não foi possível iniciar %s: %w", name, err)
	}
	if filepath.Clean(filepath.Dir(launcherPath)) != filepath.Clean(workDir) {
		return fmt.Errorf("launcher fora da pasta esperada: %s", launcherPath)
	}
	cmd := exec.Command(launcherPath)
	cmd.Dir = workDir
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("não foi possível iniciar %s: %w", name, err)
	}
	_ = cmd.Process.Release()
	return nil
}
