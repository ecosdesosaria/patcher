package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validTestManifest() *Manifest {
	hash := strings.Repeat("a", 64)
	return &Manifest{
		Version:     1,
		GeneratedAt: "2026-12-30T12:00:00Z",
		Files: []ManifestFile{
			{Path: "map0.mul", Size: 10, SHA256: hash},
			{Path: "data/art.uop", Size: 20, SHA256: strings.Repeat("b", 64)},
		},
		Patcher: PatcherManifest{
			Linux:   PatcherBinary{Path: "patcher/linux/EcosPatcher", Size: 100, SHA256: strings.Repeat("c", 64)},
			Windows: PatcherBinary{Path: "patcher/windows/EcosPatcher.exe", Size: 110, SHA256: strings.Repeat("d", 64)},
			Mac:     PatcherBinary{Path: "patcher/mac/EcosPatcher", Size: 120, SHA256: strings.Repeat("e", 64)},
		},
	}
}

func TestCrestArtWidths(t *testing.T) {
	if len(crestArt) != 10 {
		t.Fatalf("brasão deveria ter 10 linhas; tem %d", len(crestArt))
	}
	for i, line := range crestArt {
		if got := utf8.RuneCountInString(line); got != crestWidth {
			t.Errorf("linha %d do brasão tem %d runas; esperado %d", i, got, crestWidth)
		}
	}
}

func TestBannerContent(t *testing.T) {
	if patcherVersion != "1.0.4" {
		t.Fatalf("versão = %q; esperado 1.0.4", patcherVersion)
	}
	if baseURL != "https://pub-1f2ac98ec225422cad7b4b194c687a9d.r2.dev" {
		t.Fatalf("baseURL = %q", baseURL)
	}
	if siteURL != "https://ecosdesosaria.com" {
		t.Fatalf("siteURL = %q", siteURL)
	}
	if xmppRoom != "xmpp:ecosdesosaria@conference.isacloud.cc?join" {
		t.Fatalf("xmppRoom = %q", xmppRoom)
	}

	var out bytes.Buffer
	printBanner(&out, bannerInfo{
		platform: "linux/amd64",
		root:     "/tmp/ecos",
	})
	text := stripANSI(out.String())
	for _, want := range []string{
		"v1.0.4",
		"https://ecosdesosaria.com",
		"xmpp:ecosdesosaria@conference.isacloud.cc?join",
		"S  O  S  A  R  I  A",
		"Servidor de Ultima Online focado em roleplay,",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("cabeçalho não contém %q", want)
		}
	}
	for _, forbidden := range []string{"pub-1f2ac98ec225422cad7b4b194c687a9d", "r2.dev", "patch.ecosdesosaria.com", "Patch      :"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("cabeçalho não deveria expor %q", forbidden)
		}
	}

	// A caixa de erro deve mostrar ajuda, mas nunca a URL do bucket de patch.
	var fatal bytes.Buffer
	renderFatal(&fatal, fmt.Errorf("falha ao baixar o manifesto: requisição HTTP: Get %q: dial tcp: lookup pub-1f2ac98ec225422cad7b4b194c687a9d.r2.dev: no such host", baseURL+"/manifest.json?t=123"))
	fatalText := stripANSI(fatal.String())
	for _, want := range []string{"https://ecosdesosaria.com", "xmpp:ecosdesosaria@conference.isacloud.cc?join", "Pressione ENTER", "servidor-de-patch"} {
		if !strings.Contains(fatalText, want) {
			t.Errorf("caixa de erro não contém %q", want)
		}
	}
	for _, forbidden := range []string{"pub-1f2ac98ec225422cad7b4b194c687a9d", "r2.dev"} {
		if strings.Contains(fatalText, forbidden) {
			t.Errorf("caixa de erro não deveria expor %q", forbidden)
		}
	}
}

func TestRetryNoticeRedactsPatchEndpoint(t *testing.T) {
	var out bytes.Buffer
	err := fmt.Errorf("requisição HTTP: Get %q: EOF", baseURL+"/manifest.json?t=123")
	printRetryNotice(&out, "manifest.json", 1, 3, err, time.Second)
	text := stripANSI(out.String())
	for _, forbidden := range []string{"pub-1f2ac98ec225422cad7b4b194c687a9d", "r2.dev"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("aviso de retentativa não deveria expor %q:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, "servidor-de-patch") {
		t.Errorf("aviso de retentativa deveria usar o placeholder:\n%s", text)
	}
}

func TestBoxWidths(t *testing.T) {
	assertWidths := func(t *testing.T, rendered string, exact bool) {
		t.Helper()
		rendered = strings.ReplaceAll(rendered, "\r", "")
		for _, line := range strings.Split(rendered, "\n") {
			line = stripANSI(line)
			if strings.TrimSpace(line) == "" {
				continue
			}
			width := utf8.RuneCountInString(line)
			if width > panelWidth {
				t.Errorf("linha larga demais (%d > %d): %q", width, panelWidth, line)
			}
			if exact && width != panelWidth {
				t.Errorf("linha com largura %d; esperado %d: %q", width, panelWidth, line)
			}
		}
	}

	t.Run("banner", func(t *testing.T) {
		var out bytes.Buffer
		printBanner(&out, bannerInfo{
			platform: "linux/amd64",
			root:     "/home/jogador/Games/Ecos de Sosaria/uma pasta com nome bem comprido para testar o corte",
		})
		assertWidths(t, out.String(), true)
	})

	t.Run("sucesso", func(t *testing.T) {
		var out bytes.Buffer
		printSuccessBox(&out)
		assertWidths(t, out.String(), true)
	})

	t.Run("erro", func(t *testing.T) {
		var out bytes.Buffer
		renderFatal(&out, fmt.Errorf("falha ao baixar Files/data/um/caminho/muito/comprido/arquivo.mul: %s", strings.Repeat("erro ", 40)))
		assertWidths(t, out.String(), true)
	})

	t.Run("secao", func(t *testing.T) {
		var out bytes.Buffer
		printSection(&out, 2, 4, "ATUALIZAÇÃO DO PATCHER")
		assertWidths(t, out.String(), true)
	})

	t.Run("progresso", func(t *testing.T) {
		names := []string{"map0.mul", "data/um/caminho/muito/comprido/para/testar/o/corte/do/nome.uop", ""}
		for _, pct := range []int{0, 7, 45, 99, 100} {
			for _, name := range names {
				line := stripANSI(progressLine(pct, name, 12, 120))
				if got := utf8.RuneCountInString(line); got != panelWidth {
					t.Errorf("barra com %d runas; esperado %d (%d%%, %q): %q", got, panelWidth, pct, name, line)
				}
				if !strings.Contains(line, fmt.Sprintf("%3d%%", pct)) {
					t.Errorf("percentual ausente na barra: %q", line)
				}
			}
		}
	})
}

func TestValidatePortableRelPath(t *testing.T) {
	valid := []string{
		"map0.mul",
		"data/art.uop",
		"pasta com espaço/arquivo (1).bin",
		"acentuação/relatório.txt",
		".oculto",
		"a.b.c",
	}
	for _, p := range valid {
		if err := validatePortableRelPath(p); err != nil {
			t.Errorf("caminho deveria ser válido: %q: %v", p, err)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"../evil",
		"a/../../evil",
		"/absoluto",
		"a//b",
		"a/",
		`a\b`,
		"C:evil",
		"a:stream",
		"CON",
		"con.txt",
		"Data/NUL.tar.gz",
		"COM1",
		"LPT9.log",
		"termina_com_ponto.",
		"termina_com_espaco ",
		"invalido?",
		"invalido*",
		"invalido|",
		"invalido<",
		"invalido>",
		"invalido\"",
		"controle\x01.txt",
		"controle\x7f.txt",
	}
	for _, p := range invalid {
		if err := validatePortableRelPath(p); err == nil {
			t.Errorf("caminho deveria ser rejeitado: %q", p)
		}
	}
}

func TestManifestValidation(t *testing.T) {
	if err := validTestManifest().validate(); err != nil {
		t.Fatalf("manifesto base deveria ser válido: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(m *Manifest)
	}{
		{"versao", func(m *Manifest) { m.Version = 2 }},
		{"generated_at", func(m *Manifest) { m.GeneratedAt = "ontem" }},
		{"files ausente", func(m *Manifest) { m.Files = nil }},
		{"path traversal", func(m *Manifest) { m.Files[0].Path = "../fora.mul" }},
		{"path absoluto", func(m *Manifest) { m.Files[0].Path = "/etc/passwd" }},
		{"sufixo tmp reservado", func(m *Manifest) { m.Files[0].Path = "data/arquivo.tmp" }},
		{"sufixo tmp maiusculo", func(m *Manifest) { m.Files[0].Path = "data/ARQUIVO.TMP" }},
		{"duplicado case-insensitive", func(m *Manifest) { m.Files[1].Path = "MAP0.MUL" }},
		{"size negativo", func(m *Manifest) { m.Files[0].Size = -1 }},
		{"sha curto", func(m *Manifest) { m.Files[0].SHA256 = "abc" }},
		{"sha nao hex", func(m *Manifest) { m.Files[0].SHA256 = strings.Repeat("z", 64) }},
		{"patcher linux vazio", func(m *Manifest) {
			m.Patcher.Linux = PatcherBinary{}
		}},
		{"patcher size zero", func(m *Manifest) { m.Patcher.Windows.Size = 0 }},
		{"patcher remote invalido", func(m *Manifest) { m.Patcher.Mac.Path = "patcher/../mac/EcosPatcher" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := validTestManifest()
			tc.mutate(m)
			if err := m.validate(); err == nil {
				t.Fatalf("manifesto inválido foi aceito")
			}
		})
	}
}

func TestInspectInstallation(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("plataforma não suportada pelo patcher")
	}

	_, folder, launcherName, err := platformDetails(runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	exeName := "EcosPatcher"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}

	root := t.TempDir()
	exeDir := filepath.Join(root, folder)
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, exeName)
	if err := os.WriteFile(exePath, []byte("binario"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcherPath := filepath.Join(exeDir, launcherName)
	if err := os.WriteFile(launcherPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	info, err := inspectInstallation(exePath)
	if err != nil {
		t.Fatalf("instalação válida rejeitada: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if info.root != resolvedRoot {
		t.Errorf("root = %q; esperado %q", info.root, resolvedRoot)
	}
	if info.filesDir != filepath.Join(resolvedRoot, "Files") {
		t.Errorf("filesDir = %q", info.filesDir)
	}
	if fi, err := os.Stat(info.filesDir); err != nil || !fi.IsDir() {
		t.Errorf("Files/ não foi criado: %v", err)
	}
	if info.platformKey == "" {
		t.Error("platformKey vazio")
	}

	t.Run("pasta errada", func(t *testing.T) {
		wrongRoot := t.TempDir()
		wrongExe := filepath.Join(wrongRoot, exeName)
		if err := os.WriteFile(wrongExe, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := inspectInstallation(wrongExe); err == nil {
			t.Fatal("patcher fora da pasta da plataforma foi aceito")
		}
	})

	t.Run("launcher ausente", func(t *testing.T) {
		if err := os.Remove(launcherPath); err != nil {
			t.Fatal(err)
		}
		if _, err := inspectInstallation(exePath); err == nil {
			t.Fatal("instalação sem TazUOLauncher foi aceita")
		}
	})
}

func TestLocalFileMatches(t *testing.T) {
	filesDir := t.TempDir()
	content := []byte("conteudo do arquivo")
	if err := os.WriteFile(filepath.Join(filesDir, "map0.mul"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	entry := ManifestFile{Path: "map0.mul", Size: int64(len(content)), SHA256: sha256Hex(content)}

	ok, err := localFileMatches(filesDir, entry)
	if err != nil || !ok {
		t.Fatalf("arquivo íntegro deveria casar: ok=%v err=%v", ok, err)
	}

	// Mesmo tamanho, conteúdo diferente.
	if err := os.WriteFile(filepath.Join(filesDir, "map0.mul"), bytes.Repeat([]byte("x"), len(content)), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, err = localFileMatches(filesDir, entry)
	if err != nil || ok {
		t.Fatalf("arquivo adulterado não deveria casar: ok=%v err=%v", ok, err)
	}

	// Arquivo ausente.
	ok, err = localFileMatches(filesDir, ManifestFile{Path: "sub/novo.mul", Size: 1, SHA256: sha256Hex([]byte("a"))})
	if err != nil || ok {
		t.Fatalf("arquivo ausente não deveria casar: ok=%v err=%v", ok, err)
	}

	// Link simbólico como destino: não segue, trata como divergente.
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		outsideFile := filepath.Join(outside, "alvo.txt")
		if err := os.WriteFile(outsideFile, content, 0o644); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(filesDir, "link.mul")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			t.Fatal(err)
		}
		linkEntry := ManifestFile{Path: "link.mul", Size: int64(len(content)), SHA256: sha256Hex(content)}
		ok, err := localFileMatches(filesDir, linkEntry)
		if err != nil || ok {
			t.Fatalf("link simbólico no destino deveria ser tratado como divergente: ok=%v err=%v", ok, err)
		}

		// Link simbólico em diretório pai: precisa recusar antes de ler.
		linkDir := filepath.Join(filesDir, "dir-link")
		if err := os.Symlink(outside, linkDir); err != nil {
			t.Fatal(err)
		}
		parentEntry := ManifestFile{Path: "dir-link/alvo.txt", Size: int64(len(content)), SHA256: sha256Hex(content)}
		if _, err := localFileMatches(filesDir, parentEntry); err == nil {
			t.Fatal("diretório pai que é link simbólico deveria ser recusado")
		}
	}
}

func TestDownloadWithRetry(t *testing.T) {
	payload := bytes.Repeat([]byte("Ecos de Sosaria "), 1000)
	sum := sha256Hex(payload)

	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		switch {
		case n == 1:
			// Primeira tentativa: conteúdo corrompido, mesmo tamanho.
			bad := append([]byte(nil), payload...)
			bad[0] ^= 0xff
			_, _ = w.Write(bad)
		case n == 2:
			http.Error(w, "indisponível", http.StatusServiceUnavailable)
		default:
			_, _ = w.Write(payload)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "arquivo.mul.tmp")
	var out bytes.Buffer
	client := server.Client()

	err := downloadWithRetry(context.Background(), client, &out, downloadSpec{
		url:     server.URL + "/arquivo.mul?h=abc",
		dest:    dest,
		size:    int64(len(payload)),
		sha256:  sum,
		label:   "arquivo.mul",
		timeout: downloadTimeout(int64(len(payload))),
	})
	if err != nil {
		t.Fatalf("download deveria ter sucesso na 3ª tentativa: %v\n%s", err, stripANSI(out.String()))
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("tentativas = %d; esperado 3", got)
	}
	gotData, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotData, payload) {
		t.Fatal("conteúdo baixado difere do esperado")
	}
	text := stripANSI(out.String())
	if strings.Count(text, "[AVISO]") != 2 {
		t.Errorf("esperava 2 avisos de nova tentativa; saída:\n%s", text)
	}
}

func TestDownloadPermanentErrorDoesNotRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()

	var out bytes.Buffer
	err := downloadWithRetry(context.Background(), server.Client(), &out, downloadSpec{
		url:     server.URL + "/nao-existe.bin",
		dest:    filepath.Join(t.TempDir(), "nao-existe.bin.tmp"),
		size:    10,
		sha256:  strings.Repeat("0", 64),
		label:   "nao-existe.bin",
		timeout: downloadTimeout(10),
	})
	if err == nil {
		t.Fatal("404 deveria gerar erro")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("404 não deveria ter retentativa: tentativas = %d", got)
	}
}

func TestDownloadSizeMismatchIsRetryable(t *testing.T) {
	payload := []byte("curto")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dest := filepath.Join(t.TempDir(), "x.tmp")
	err := downloadAttempt(context.Background(), server.Client(), downloadSpec{
		url:     server.URL,
		dest:    dest,
		size:    int64(len(payload)) + 10,
		sha256:  sha256Hex(payload),
		timeout: downloadTimeout(100),
	})
	if err == nil || !isRetryable(err) {
		t.Fatalf("tamanho divergente deveria ser erro retentável; err=%v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("temporário deveria ter sido removido; stat err=%v", statErr)
	}
}

func TestRemoteFileObjectPath(t *testing.T) {
	got, err := remoteFileObjectPath("data/art.uop")
	if err != nil {
		t.Fatal(err)
	}
	if want := remoteFilesPrefix + "/data/art.uop"; remoteFilesPrefix != "" && got != want {
		t.Fatalf("remoteFileObjectPath = %q; esperado %q", got, want)
	}
}

func TestInstallSelfUpdateHelpers(t *testing.T) {
	t.Run("unix", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "EcosPatcher")
		newFile := exe + ".new"
		if err := os.WriteFile(exe, []byte("antigo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(newFile, []byte("novo"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := installUnixSelfUpdate(exe, newFile); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(exe)
		if err != nil || string(data) != "novo" {
			t.Fatalf("conteúdo após update = %q, err=%v", data, err)
		}
		if _, err := os.Stat(newFile); !os.IsNotExist(err) {
			t.Fatalf(".new deveria ter sido renomeado; stat err=%v", err)
		}
		if runtime.GOOS != "windows" {
			fi, err := os.Stat(exe)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode()&0o111 == 0 {
				t.Fatal("novo patcher deveria ser executável")
			}
		}
	})

	t.Run("windows", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "EcosPatcher.exe")
		newFile := exe + ".new"
		oldFile := exe + ".old"
		if err := os.WriteFile(exe, []byte("antigo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(newFile, []byte("novo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := installWindowsSelfUpdate(exe, newFile); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(exe); string(data) != "novo" {
			t.Fatalf("exe após update = %q; esperado novo", data)
		}
		if data, _ := os.ReadFile(oldFile); string(data) != "antigo" {
			t.Fatalf(".old = %q; esperado antigo", data)
		}
		if _, err := os.Stat(newFile); !os.IsNotExist(err) {
			t.Fatalf(".new deveria ter sido renomeado; stat err=%v", err)
		}

		// Segunda atualização: o .old remanescente deve ser removido antes.
		if err := os.WriteFile(newFile, []byte("novissimo"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := installWindowsSelfUpdate(exe, newFile); err != nil {
			t.Fatalf("segunda atualização falhou: %v", err)
		}
		if data, _ := os.ReadFile(exe); string(data) != "novissimo" {
			t.Fatalf("exe após 2ª atualização = %q", data)
		}
		if data, _ := os.ReadFile(oldFile); string(data) != "novo" {
			t.Fatalf(".old após 2ª atualização = %q; esperado novo", data)
		}
	})
}

func TestUpdateGameFilesEndToEnd(t *testing.T) {
	remoteFiles := map[string][]byte{
		"/Files/map0.mul":        []byte("mapa novo\n"),
		"/Files/data/art.uop":    []byte("arte nova\n"),
		"/Files/zero.dat":        {},
		"/Files/sub/mais/um.bin": {0x00, 0x01, 0x02, 0xff},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := remoteFiles[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()

	root := t.TempDir()
	filesDir := filepath.Join(root, "Files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, "map0.mul"), []byte("mapa velho\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, "extra.txt"), []byte("preservar"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := make([]ManifestFile, 0, len(remoteFiles))
	for p, data := range remoteFiles {
		entry := ManifestFile{
			Path:   strings.TrimPrefix(p, "/Files/"),
			Size:   int64(len(data)),
			SHA256: sha256Hex(data),
		}
		files = append(files, entry)
	}

	var out bytes.Buffer
	a := &app{
		out:     &out,
		client:  server.Client(),
		baseURL: server.URL,
		info:    &installInfo{filesDir: filesDir},
		manifest: &Manifest{
			Version: 1,
			Files:   files,
		},
	}

	if err := a.updateGameFiles(context.Background()); err != nil {
		t.Fatalf("updateGameFiles falhou: %v\n%s", err, stripANSI(out.String()))
	}

	for p, data := range remoteFiles {
		local := filepath.Join(filesDir, filepath.FromSlash(strings.TrimPrefix(p, "/Files/")))
		got, err := os.ReadFile(local)
		if err != nil {
			t.Errorf("arquivo %s não existe: %v", local, err)
			continue
		}
		if !bytes.Equal(got, data) {
			t.Errorf("conteúdo de %s = %q; esperado %q", local, got, data)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(filesDir, "extra.txt")); string(got) != "preservar" {
		t.Errorf("arquivo extra do jogador foi alterado: %q", got)
	}
	if strings.Contains(stripANSI(out.String()), "100%") == false {
		t.Errorf("saída deveria mostrar progresso em 100%%:\n%s", stripANSI(out.String()))
	}

	// Nada a fazer na segunda passada.
	out.Reset()
	if err := a.updateGameFiles(context.Background()); err != nil {
		t.Fatalf("segunda passada falhou: %v", err)
	}
	if !strings.Contains(stripANSI(out.String()), "está em dia") {
		t.Errorf("segunda passada deveria indicar Files/ em dia:\n%s", stripANSI(out.String()))
	}

	// Deve funcionar também quando o único download tem 0 bytes.
	zeroDir := filepath.Join(root, "FilesZero")
	if err := os.MkdirAll(zeroDir, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	zeroApp := &app{
		out:     &out,
		client:  server.Client(),
		baseURL: server.URL,
		info:    &installInfo{filesDir: zeroDir},
		manifest: &Manifest{Version: 1, Files: []ManifestFile{{
			Path: "zero.dat", Size: 0, SHA256: sha256Hex(nil),
		}}},
	}
	if err := zeroApp.updateGameFiles(context.Background()); err != nil {
		t.Fatalf("update só com arquivo vazio falhou: %v\n%s", err, stripANSI(out.String()))
	}
	if fi, err := os.Stat(filepath.Join(zeroDir, "zero.dat")); err != nil || fi.Size() != 0 {
		t.Fatalf("zero.dat não foi criado corretamente: fi=%v err=%v", fi, err)
	}
}

func TestUpdateGameFilesRejectsSymlinkParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("criação de symlink pode exigir privilégio no Windows")
	}

	payload := []byte("nao deve escapar")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	root := t.TempDir()
	filesDir := filepath.Join(root, "Files")
	outside := filepath.Join(root, "fora")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(filesDir, "escapar")); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	a := &app{
		out:     &out,
		client:  server.Client(),
		baseURL: server.URL,
		info:    &installInfo{filesDir: filesDir},
		manifest: &Manifest{Version: 1, Files: []ManifestFile{{
			Path: "escapar/pwn.txt", Size: int64(len(payload)), SHA256: sha256Hex(payload),
		}}},
	}
	if err := a.updateGameFiles(context.Background()); err == nil {
		t.Fatal("update através de diretório que é link simbólico deveria falhar")
	}
	if _, err := os.Stat(filepath.Join(outside, "pwn.txt")); !os.IsNotExist(err) {
		t.Fatalf("arquivo foi escrito fora de Files/: stat err=%v", err)
	}
}

func TestURLLayerRequiresHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"https://user:pass@example.com",
		"https://example.com/?x=1",
		"https://example.com/#frag",
		"ftp://example.com",
	} {
		if _, err := normalizeBaseURL(raw); err == nil {
			t.Errorf("normalizeBaseURL deveria rejeitar %q", raw)
		}
	}

	base, err := normalizeBaseURL("https://example.com/base/")
	if err != nil {
		t.Fatalf("URL https válida rejeitada: %v", err)
	}
	if base != "https://example.com/base" {
		t.Fatalf("base normalizada = %q", base)
	}
	if got, err := resolveURL(base, "Files/map0.mul"); err != nil || got != "https://example.com/base/Files/map0.mul" {
		t.Fatalf("resolveURL = %q, err=%v", got, err)
	}
	if _, err := resolveURL("http://example.com", "Files/map0.mul"); err == nil {
		t.Fatal("resolveURL deveria rejeitar base HTTP")
	}
}

func TestHTTPClientHardening(t *testing.T) {
	client := newHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transporte inesperado: %T", client.Transport)
	}
	if transport.TLSClientConfig == nil {
		t.Fatal("TLSClientConfig deveria estar definido")
	}
	if transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify não pode ser true")
	}
	if transport.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatalf("versão mínima de TLS fraca: %d", transport.TLSClientConfig.MinVersion)
	}
	if client.CheckRedirect == nil {
		t.Fatal("CheckRedirect deveria bloquear redirecionamentos")
	}

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "destino")
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/manifest.json", http.StatusFound)
	}))
	defer redirector.Close()

	resp, err := client.Get(redirector.URL + "/manifest.json")
	if err != nil {
		t.Fatalf("erro inesperado ao receber 302: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d; esperado 302 sem seguir redirecionamento", resp.StatusCode)
	}
	if targetHits.Load() != 0 {
		t.Fatal("o cliente seguiu o redirecionamento para outro host")
	}

	// O mesmo redirect deve virar erro permanente no download (sem retentativas).
	dest := filepath.Join(t.TempDir(), "x.tmp")
	err = downloadAttempt(context.Background(), client, downloadSpec{
		url:     redirector.URL + "/x",
		dest:    dest,
		size:    3,
		sha256:  sha256Hex([]byte("abc")),
		timeout: downloadTimeout(3),
	})
	if err == nil || isRetryable(err) {
		t.Fatalf("redirect deveria ser erro permanente; err=%v retryable=%v", err, isRetryable(err))
	}
}

func TestValidateLauncherFile(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "TazUOLauncher")
	if err := os.WriteFile(regular, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := validateLauncherFile(regular, "TazUOLauncher"); err != nil {
		t.Fatalf("launcher regular rejeitado: %v", err)
	}

	if runtime.GOOS != "windows" {
		noExec := filepath.Join(dir, "SemExec")
		if err := os.WriteFile(noExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := validateLauncherFile(noExec, "SemExec"); err == nil {
			t.Fatal("launcher sem permissão de execução deveria ser rejeitado")
		}

		link := filepath.Join(dir, "LauncherLink")
		if err := os.Symlink(regular, link); err != nil {
			t.Fatal(err)
		}
		if err := validateLauncherFile(link, "LauncherLink"); err == nil {
			t.Fatal("launcher que é link simbólico deveria ser rejeitado")
		}
	}
}

func TestFetchManifestAttempt(t *testing.T) {
	m := validTestManifest()
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer server.Close()

	got, err := fetchManifestAttempt(context.Background(), server.Client(), server.URL+"/manifest.json")
	if err != nil {
		t.Fatalf("manifesto válido rejeitado: %v", err)
	}
	if len(got.Files) != 2 || got.Patcher.Linux.SHA256 != m.Patcher.Linux.SHA256 {
		t.Fatalf("manifesto decodificado incorretamente: %+v", got)
	}

	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":99}`)
	}))
	defer badServer.Close()
	if _, err := fetchManifestAttempt(context.Background(), badServer.Client(), badServer.URL+"/manifest.json"); err == nil {
		t.Fatal("manifesto inválido deveria ser rejeitado")
	}
}
