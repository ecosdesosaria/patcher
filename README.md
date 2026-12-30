# Ecos de Sosaria — Patcher & Launcher v1.0.4

Patcher/launcher em Go puro para o shard **Ecos de Sosaria** (Ultima Online / cliente TazUO), com atualização do próprio patcher e atualização dos arquivos do jogo hospedados no Cloudflare R2.

- **Site oficial:** <https://ecosdesosaria.com>
- **Dúvidas? XMPP:** `xmpp:ecosdesosaria@conference.isacloud.cc?join`

Novidades da **v1.0.4** (endurecimento de segurança):

- HTTP só é aceito sobre **HTTPS** (`normalizeBaseURL` e `resolveURL` rejeitam `http://`).
- O cliente HTTP **não segue redirecionamentos** (`CheckRedirect` retorna `http.ErrUseLastResponse`); respostas `3xx` viram erro permanente, bloqueando downgrade HTTPS→HTTP e desvio para outro host.
- TLS explícito com `MinVersion: tls.VersionTLS12`, verificação normal de certificados (sem `InsecureSkipVerify`) e limite de 1 MiB para cabeçalhos de resposta.
- O launcher (`TazUOLauncher`) não pode ser link simbólico e é revalidado imediatamente antes do `exec.Command`.
- Manifestos não podem listar arquivos terminados em `.tmp` (sufixo reservado aos downloads temporários), evitando colisão/remoção de arquivo válido.
- Testes novos cobrem HTTPS obrigatório, bloqueio de redirect, TLS e validação do launcher.

Novidades da **v1.0.3** (mantidas):

- Endpoint de atualização alterado para o bucket público `https://pub-1f2ac98ec225422cad7b4b194c687a9d.r2.dev` (`baseURL` em `main.go`).
- A URL do bucket **não é exibida na interface**: a linha `Patch` saiu do painel de informações, e avisos de retentativa e a caixa de erro substituem a URL/host por `servidor-de-patch`.
- O endereço do site e o XMPP continuam visíveis no cabeçalho e em “Precisa de ajuda?”.

Novidades da **v1.0.2** (mantidas):

- No Linux, ao abrir o `EcosPatcher` com duplo clique (sem terminal), ele detecta que não há TTY e se reabre automaticamente dentro de um emulador de terminal gráfico, encerrando o processo original. Assim o cabeçalho, o progresso e principalmente a caixa de erro com “Pressione ENTER” ficam visíveis.
- `ECOS_PATCHER_NO_TERMINAL=1` desativa a reabertura (útil para scripts/automação).
- O terminal só é aberto quando não há TTY em stdin/stdout/stderr e existe sessão gráfica (`DISPLAY` ou `WAYLAND_DISPLAY`). Quando o patcher já roda em um terminal, nada muda.

Novidades da **v1.0.1** (mantidas):

- Tema em modo texto inspirado no site: cabeçalho em cedro/vinho com o brasão dos Ecos de Sosaria desenhado em arte Braille, pergaminho claro, molduras em cedro, faixas em gradiente (verde → erva → água → cedro → vinho) e barra de progresso com o mesmo gradiente.
- Endereço do site e canal XMPP exibidos no painel de informações e na caixa de erro ("Precisa de ajuda?").

Características gerais:

- Binário único e estático (`CGO_ENABLED=0`), sem dependências externas em tempo de execução.
- Cross-compile a partir do Linux para `linux/amd64`, `windows/amd64`, `darwin/amd64` e `darwin/arm64`.
- Cores ANSI truecolor (24 bits), suportadas por Windows Terminal/CMD moderno, Linux e macOS; a interface continua 100% em modo texto.
- Nunca toca em `Profiles/` nem nos arquivos do TazUO.

## Arquivos do projeto

| Arquivo | Função |
|---|---|
| `main.go` | Lógica do patcher/launcher (instalação, manifesto, self-update, downloads, lançamento) |
| `ui.go` | Tema visual "Ecos de Sosaria": paleta do site, brasão, cabeçalho, caixas, progresso e textos |
| `gen_manifest.go` | Gerador do `manifest.json` (tem `//go:build ignore`; rode com `go run gen_manifest.go`) |
| `platform_unix.go` | `setsid` para desacoplar o cliente no Linux/macOS |
| `platform_windows.go` | Habilita ANSI/UTF-8 no console e usa `DETACHED_PROCESS` no Windows |
| `terminal_linux.go` | Reabre o patcher em um emulador de terminal no Linux quando iniciado sem TTY (duplo clique) |
| `terminal_other.go` | Stub da reabertura em Windows/macOS |
| `main_test.go` | Testes unitários e de integração (`go test ./...`) |
| `manifest.example.json` | Exemplo real de manifesto gerado |
| `go.mod` | Módulo `ecos-patcher`, sem dependências |

## Estrutura da instalação do jogador

O jogador pode colocar a pasta raiz em qualquer lugar. O patcher descobre a raiz subindo um nível a partir da própria pasta (`os.Executable()` + `../`).

```text
Ecos de Sosaria/                 <- RAIZ (qualquer caminho)
├── Files/                       <- ÚNICO lugar onde arquivos do jogo são atualizados
│   ├── map0.mul
│   └── data/art.uop
├── Linux/
│   ├── TazUOLauncher            <- nunca é modificado
│   └── EcosPatcher              <- patcher em execução
├── Windows/
│   ├── TazUOLauncher.exe
│   └── EcosPatcher.exe
├── Mac/
│   ├── TazUOLauncher
│   └── EcosPatcher
└── Profiles/                    <- nunca é tocado (nem outros arquivos do TazUO)
```

O patcher valida no início: está dentro da pasta da plataforma (`Linux`, `Windows` ou `Mac`), existe `Files/` (é criada se faltar) e existe o `TazUOLauncher` correspondente na mesma pasta. Em Linux/macOS o launcher precisa ter permissão de execução; o patcher apenas avisa e não altera o arquivo.

## Configuração

No topo de `main.go`:

```go
const (
	// EDITE AQUI: URL pública do bucket R2 (sem a barra final).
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
```

Layout padrão no bucket R2:

```text
manifest.json
Files/...                         <- conteúdo local de Files/ (subpastas preservadas)
patcher/linux/EcosPatcher
patcher/windows/EcosPatcher.exe
patcher/mac/EcosPatcher
```

O patcher baixa cada item de `manifest.files` de `baseURL + "/" + remoteFilesPrefix + "/" + path` (com `remoteFilesPrefix = "Files"`, `map0.mul` vira `https://pub-1f2ac98ec225422cad7b4b194c687a9d.r2.dev/Files/map0.mul`). Se preferir publicar o conteúdo de `Files/` na raiz do bucket, troque `remoteFilesPrefix` para `""` e faça upload de `Files/*` para a raiz. Os caminhos remotos dos binários do patcher são definidos em `gen_manifest.go` (`patcher/linux/...`, `patcher/windows/...`, `patcher/mac/...`). A URL de `baseURL` é usada apenas internamente: não aparece no cabeçalho nem nas mensagens de erro exibidas ao jogador (o texto é redigido para `servidor-de-patch`).

## Visual (tema do site, em modo texto)

A interface usa a paleta oficial do site (`--irish`, `--herb-blend`, `--aqua-lake`, `--haunting-melody`, `--cedar-staff`, `--paper-light`, `--paper-medium`, `--paper-dark` e `--text-dark`) em ANSI truecolor:

```text
[faixa em gradiente: verde → erva → água → cedro → vinho]
[cedro]  brasão Braille      E  C  O  S    D  E    S  O  S  A  R  I  A
[cedro]  dos Ecos de         ──────────────  ◆  ──────────────
[cedro]  Sosaria             Servidor de Ultima Online focado em roleplay,
[cedro]                      onde suas ações moldam o mundo.
[cedro]                      PATCHER & LAUNCHER  ·  v1.0.4
[borda inferior em vinho]
╔══════════════════════════════════════════════════════════════════════════════╗
║ Plataforma : linux/amd64                                                   ║
║ Instalação : /caminho/para/Ecos de Sosaria                                 ║
║ Site       : https://ecosdesosaria.com                                     ║
║ XMPP       : xmpp:ecosdesosaria@conference.isacloud.cc?join                ║
╚══════════════════════════════════════════════════════════════════════════════╝
```

- Cada seção começa com a faixa em gradiente e um título centralizado entre ornamentos `◆`, como os blocos `.uo-section` do site.
- A barra de progresso usa o mesmo gradiente na parte preenchida: `[████████░░░░░░░░] 45% [1/4] arquivo.mul`.
- O brasão é uma arte Braille de 13×10 derivada do símbolo do logo; o wordmark e os textos usam o pergaminho e o vinho do site.
- A caixa de erro também traz o site e o XMPP em "Precisa de ajuda?".
- Os códigos ANSI são emitidos em todas as linhas (inclusive quando a saída é redirecionada); em terminal com suporte a truecolor o resultado é o descrito acima.

## Abrir terminal no Linux (duplo clique)

Um executável ELF não tem um terminal associado: ao receber duplo clique, o gerenciador de arquivos roda o binário diretamente, sem TTY. Desde a v1.0.2 o patcher resolve isso sozinho:

1. No início de `main()`, `relaunchInTerminal()` verifica se stdin, stdout e stderr são terminais reais (ioctl `TCGETS`).
2. Se **nenhum** for terminal e existir sessão gráfica (`DISPLAY` ou `WAYLAND_DISPLAY`), ele procura um emulador no `PATH`, nesta ordem: `x-terminal-emulator`, `gnome-terminal`, `konsole`, `xfce4-terminal`, `mate-terminal`, `kgx`, `ptyxis`, `lxterminal`, `qterminal`, `tilix`, `terminator`, `kitty`, `alacritty`, `wezterm`, `foot`, `xterm`.
3. Inicia o emulador com o próprio executável (mesmo caminho absoluto e argumentos), define `ECOS_PATCHER_IN_TERMINAL=1` e encerra o processo original.
4. A instância dentro do terminal roda normalmente: mostra o cabeçalho, baixa o manifesto, exibe a caixa de erro e aguarda `ENTER` se algo falhar.

Detalhes:

- Se o patcher já foi iniciado por um terminal (inclusive com apenas stdout redirecionado), a reabertura **não** acontece.
- Sem `DISPLAY`/`WAYLAND_DISPLAY` (SSH, cron, CI), continua rodando no modo texto normal, sem tentar abrir janela.
- Para scripts que rodam em sessão gráfica e redirecionam os três descritores, use `ECOS_PATCHER_NO_TERMINAL=1 ./EcosPatcher`.
- Se nenhum emulador conhecido estiver instalado, o patcher continua rodando em segundo plano como antes, em vez de falhar.
- Não é necessário instalar nada além de um emulador de terminal comum. O binário continua sendo um único arquivo estático.

## Compilação (a partir do Linux)

O `go.mod` já acompanha o projeto. Se estivesse começando do zero:

```bash
go mod init ecos-patcher
```

Build dos quatro alvos:

```bash
mkdir -p dist/linux dist/windows dist/mac-amd64 dist/mac-arm64

GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/linux/EcosPatcher .
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/windows/EcosPatcher.exe .
GOOS=darwin  GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/mac-amd64/EcosPatcher .
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/mac-arm64/EcosPatcher .
```

`gen_manifest.go` é ignorado pelo `go build` por causa da tag `//go:build ignore`.

> **macOS:** o manifesto tem um único campo `patcher.mac` e o gerador lê `Mac/EcosPatcher`. Escolha a arquitetura no momento de montar o pacote (`dist/mac-arm64/EcosPatcher` para Apple Silicon ou `dist/mac-amd64/EcosPatcher` para Intel) e copie para `Mac/EcosPatcher`. O código compila para as duas arquiteturas; para atender ambas com um único arquivo seria preciso um binário universal (fat Mach-O) em `Mac/EcosPatcher`.

## Gerar o manifesto e publicar

Monte uma pasta de release com a mesma estrutura que o gerador espera:

```bash
mkdir -p release/Linux release/Windows release/Mac
cp dist/linux/EcosPatcher        release/Linux/EcosPatcher
cp dist/windows/EcosPatcher.exe  release/Windows/EcosPatcher.exe
cp dist/mac-arm64/EcosPatcher    release/Mac/EcosPatcher

# Files/ deve existir em release/ (copie/sincronize a pasta local do jogo)
cp -r Files release/Files
```

Gere o manifesto:

```bash
go run gen_manifest.go -root release
# ou: go run gen_manifest.go -root release -out manifest.json
```

O gerador:

- varre `release/Files/` (ignora arquivos e pastas cujo nome termina em `.tmp`, sem diferenciar maiúsculas/minúsculas);
- calcula tamanho e SHA-256 de cada arquivo, com caminhos relativos em `/` e ordenados;
- calcula SHA-256 e tamanho apenas de `Linux/EcosPatcher`, `Windows/EcosPatcher.exe` e `Mac/EcosPatcher`, ignorando todo o resto dessas pastas;
- grava `manifest.json` atomicamente (`manifest.json.tmp` → `manifest.json`);
- falha sem gerar manifesto parcial se algum dos três binários estiver ausente ou se houver nome de arquivo inválido para Linux/macOS/Windows (ex.: `CON`, `a:b`, `arquivo.`).

Depois faça upload para o R2:

| Origem local | Chave no bucket |
|---|---|
| `release/manifest.json` | `manifest.json` |
| `release/Files/...` | `Files/...` (ou a raiz, se `remoteFilesPrefix = ""`) |
| `release/Linux/EcosPatcher` | `patcher/linux/EcosPatcher` |
| `release/Windows/EcosPatcher.exe` | `patcher/windows/EcosPatcher.exe` |
| `release/Mac/EcosPatcher` | `patcher/mac/EcosPatcher` |

> **Ordem de publicação:** suba os binários e o `manifest.json` juntos. O patcher em execução compara o próprio SHA-256 com o hash do manifesto; se você copiar um binário novo para a instalação antes de atualizar o manifesto no R2, ele vai se autoatualizar de volta para a versão antiga. O caminho mais seguro é enviar primeiro `patcher/...` e, em seguida, `manifest.json`.

### Exemplo de `manifest.json`

O arquivo `manifest.example.json` foi gerado pelo próprio script; o formato é:

```json
{
  "version": 1,
  "generated_at": "2026-12-30T14:35:24Z",
  "files": [
    {
      "path": "data/art.uop",
      "size": 16,
      "sha256": "3ba81c932667ddb2868331addb2b28ccd0d7c54151a6e78e03c0b897ffa24355"
    },
    {
      "path": "map0.mul",
      "size": 21,
      "sha256": "010be46a204d0e345c0abd6def080e74f29fac6432952c33581cd3dec749d3dc"
    }
  ],
  "patcher": {
    "linux": {
      "path": "patcher/linux/EcosPatcher",
      "size": 5279896,
      "sha256": "e7a2eadb636917796456870a21e036ad76cdefd05b0563bd79834bd28a9a442d"
    },
    "windows": {
      "path": "patcher/windows/EcosPatcher.exe",
      "size": 5446144,
      "sha256": "f441a07a3623e39a08c4d4020c30dd7b4daffdba74a15189ce4a6b30a4ecaf32"
    },
    "mac": {
      "path": "patcher/mac/EcosPatcher",
      "size": 5146786,
      "sha256": "313b553ed61390eddda4e744af2426a3701ea36c92db3ca1783b39e3aa075293"
    }
  }
}
```

## Fluxo de execução

1. Limpa a tela, mostra o banner e valida a instalação relativa ao executável.
2. Baixa `manifest.json` (até 3 tentativas em falhas de rede/HTTP 5xx, 408, 425 ou 429; timeout de 15 s por tentativa). A URL do manifesto recebe `?t=<timestamp>` e é pedida com `Cache-Control: no-cache` para evitar cache antigo do Cloudflare.
3. **Self-update do patcher:** compara o SHA-256 do executável em uso com `patcher.<plataforma>`. Se diferente:
   - baixa para `<patcher>.new` na mesma pasta, com até 3 tentativas, validando tamanho e SHA-256;
   - Linux/macOS: `chmod 0755` e `rename` atômico sobre o executável antigo;
   - Windows: remove um `.old` anterior, renomeia o executável em uso para `<patcher>.exe.old`, renomeia o `.new` para o nome original (com rollback em caso de falha) e reinicia;
   - inicia a nova instância no mesmo console e encerra a antiga. Ao iniciar, o patcher sempre tenta remover `<patcher>.old` (inclusive em segundo plano por alguns segundos no Windows, enquanto a instância antiga termina de sair).
4. **Arquivos do jogo:** percorre somente `manifest.files`, sempre dentro de `Files/`. Calcula o SHA-256 de cada arquivo local; baixa apenas ausentes ou divergentes, criando subpastas. Cada download vai para `<arquivo>.tmp`, é validado por tamanho e SHA-256 e só então é renomeado sobre o destino. São até 3 tentativas por arquivo, com espera de 1 s e 2 s. Arquivos locais que não estão no manifesto são preservados.
5. Mostra `SISTEMA PRONTO! INICIANDO ECOS DE SOSARIA...`, aguarda 1 segundo, inicia o `TazUOLauncher` da mesma pasta de forma desacoplada (`setsid` no Linux/macOS; `DETACHED_PROCESS` no Windows) e encerra o patcher.
6. Em qualquer erro, mostra a caixa `FALHA NO PATCHER` e aguarda `ENTER` antes de sair com código 1.

### Proteções

- `Files/` não pode ser link simbólico; nenhum componente de subpasta em `Files/` pode ser link simbólico ou arquivo comum. Se o próprio arquivo destino for um link simbólico, ele é tratado como divergente e substituído pelo arquivo real (o alvo do link não é tocado).
- Caminhos do manifesto são validados antes de qualquer download: apenas relativos, com `/`, sem `..`, sem barra invertida, sem `:`, sem caracteres inválidos no Windows, sem nomes reservados (`CON`, `NUL`, `COM1`, `LPT1` etc.) e sem duplicatas que colidam ignorando maiúsculas/minúsculas.
- `TazUOLauncher`, `Profiles/` e qualquer outro arquivo das pastas `Linux/`, `Windows/` e `Mac/` nunca são abertos para escrita. Os únicos arquivos modificados nessas pastas são o próprio executável do patcher, `.new` e `.old`.
- Downloads usam `?h=<16 primeiros hex do SHA-256>` como chave de cache, para que uma versão antiga em cache não seja servida após uma atualização.
- Toda comunicação usa exclusivamente HTTPS com validação normal de certificados e TLS mínimo 1.2. Redirecionamentos HTTP não são seguidos; qualquer `3xx` é erro permanente.
- O `manifest.json` é limitado a 8 MiB e os downloads são gravados em streaming, com tamanho máximo esperado e hash SHA-256 conferidos antes de qualquer instalação.
- O `TazUOLauncher` precisa ser um arquivo regular (não link simbólico), com permissão de execução em Linux/macOS, e é revalidado imediatamente antes de ser iniciado com `exec.Command` (sem shell).
- Nomes de arquivo terminados em `.tmp` são rejeitados no manifesto para não colidirem com os temporários de download.
- **Limitação conhecida:** o manifesto não possui assinatura digital; a confiança atual depende do HTTPS e da segurança do bucket R2. Comprometer o bucket permite publicar um patcher malicioso no auto-update. A correção recomendada é assinar o manifesto com Ed25519 e embutir apenas a chave pública no patcher.

## Testes

```bash
go test ./...
go vet ./...
```

Os testes cobrem validação de manifesto e caminhos, layout da instalação, hash local, downloads com retentativa/corrupção/404, atualização segura via `.tmp`, preservação de arquivos extras, bloqueio de escape por link simbólico, os helpers de self-update Unix/Windows, as larguras do tema (brasão, caixas, faixas e barra de progresso), a presença do site, XMPP e versão `1.0.4` no cabeçalho e na caixa de erro, a ausência da URL do bucket no cabeçalho/avisos/erros (substituída por `servidor-de-patch`), a reabertura automática em terminal no Linux (incluindo `ECOS_PATCHER_NO_TERMINAL` e ausência de sessão gráfica), HTTPS obrigatório, bloqueio de redirecionamentos HTTP, TLS mínimo 1.2, rejeição de `.tmp` no manifesto e rejeição de launcher que seja link simbólico.
