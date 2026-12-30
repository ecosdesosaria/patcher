package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ============================================================================
//  TEMA "ECOS DE SOSARIA" (pergaminho, vinho e ouro) — 100% modo texto
// ============================================================================
//
// A paleta reproduz o site https://ecosdesosaria.com:
//   - cabeçalho em cedro/vinho com o brasão e o wordmark em creme;
//   - corpo em pergaminho claro com texto em marrom-escuro;
//   - faixas em gradiente verde -> erva -> água -> cedro -> vinho;
//   - links e destaques em vinho (--haunting-melody).
//
// As cores usam ANSI truecolor (24 bits), suportado por Windows Terminal/CMD
// moderno, Linux e macOS.

const (
	panelWidth   = 78
	panelInner   = panelWidth - 4
	progressBarW = 32
)

// Paleta do site (nomes inspirados nas variáveis CSS originais).
const (
	colIrish       uint32 = 0x3d8f58 // --irish
	colHerb        uint32 = 0x478570 // --herb-blend
	colAqua        uint32 = 0x339999 // --aqua-lake
	colOxblood     uint32 = 0x551910 // --haunting-melody
	colCedar       uint32 = 0x8f493d // --cedar-staff
	colPaperLight  uint32 = 0xf8f3e6 // --paper-light
	colPaperMedium uint32 = 0xe8d9c3 // --paper-medium
	colPaperDark   uint32 = 0xd9c8a9 // --paper-dark
	colInk         uint32 = 0x2d1b10 // --text-dark
)

// Variações para texto colorido sobre pergaminho (contraste um pouco maior)
// e dourado usado apenas em ornamentos.
const (
	colGreenInk uint32 = 0x2f7d49
	colAquaInk  uint32 = 0x247878
	colAmberInk uint32 = 0x9a5a22
	colGold     uint32 = 0xb07c3f
	colCrest    uint32 = 0xf1ddb5
)

const resetSGR = "\x1b[0m"

var gradientStops = []uint32{colIrish, colHerb, colAqua, colCedar, colOxblood}

// Brasão dos Ecos de Sosaria (o mesmo símbolo do logo do site), convertido
// para arte Braille de 13 colunas x 10 linhas. As linhas têm exatamente 13
// caracteres cada.
var crestArt = []string{
	"      ⣶      ",
	" ⣠⠖  ⢠⣿⡄  ⠲⣄ ",
	"⢰⡏   ⠐⣿⠂   ⢹⡆",
	"⢸⣿⣄  ⣠⣿⣄  ⣠⣿⡇",
	" ⠹⢿⣿⣿⣿⣿⣿⣿⣿⡿⠋ ",
	"⢧⣀⡀⢸⣟⢿⣿⡿⢻⡇⢀⣀⣼",
	" ⠙⠻⡏⠻⣿⣿⣿⠏⠻⠟⠋ ",
	"    ⠠⣟⣿⢿⠄    ",
	"      ⣿      ",
	"      ⠿      ",
}

const (
	crestWidth        = 13
	bannerLeftMargin  = 5
	bannerTextGap     = 5
	bannerRightMargin = 2
	bannerTextWidth   = panelWidth - bannerLeftMargin - crestWidth - bannerTextGap - bannerRightMargin
	infoLabelWidth    = 11
)

// ============================================================================
//  CORES: pequenos utilitários ANSI truecolor
// ============================================================================

func rgbSGR(color uint32) string {
	return strconv.Itoa(int(color>>16&0xff)) + ";" +
		strconv.Itoa(int(color>>8&0xff)) + ";" +
		strconv.Itoa(int(color&0xff))
}

// paint devolve o texto com primeiro plano, fundo e atributos explícitos.
// Cada segmento é autossuficiente (não depende do estado anterior da linha).
// Atributos usuais: "1" negrito, "2" esmaecido, "3" itálico, "4" sublinhado.
func paint(text string, fg, bg uint32, attrs ...string) string {
	var b strings.Builder
	b.WriteString("\x1b[0")
	for _, attr := range attrs {
		if attr != "" {
			b.WriteByte(';')
			b.WriteString(attr)
		}
	}
	b.WriteString(";38;2;")
	b.WriteString(rgbSGR(fg))
	b.WriteString(";48;2;")
	b.WriteString(rgbSGR(bg))
	b.WriteByte('m')
	b.WriteString(text)
	return b.String()
}

// paintBg pinta apenas o fundo (usado nas células da faixa em gradiente).
func paintBg(text string, bg uint32) string {
	return "\x1b[0;48;2;" + rgbSGR(bg) + "m" + text
}

func mixColor(a, b uint32, t float64) uint32 {
	ar, ag, ab := float64(a>>16&0xff), float64(a>>8&0xff), float64(a&0xff)
	br, bg, bb := float64(b>>16&0xff), float64(b>>8&0xff), float64(b&0xff)
	r := uint32(ar + (br-ar)*t + 0.5)
	g := uint32(ag + (bg-ag)*t + 0.5)
	bl := uint32(ab + (bb-ab)*t + 0.5)
	return r<<16 | g<<8 | bl
}

func gradientColorAt(pos, total int) uint32 {
	if total <= 1 {
		return gradientStops[0]
	}
	if pos < 0 {
		pos = 0
	}
	if pos >= total {
		pos = total - 1
	}
	scaled := float64(pos) / float64(total-1) * float64(len(gradientStops)-1)
	idx := int(scaled)
	if idx >= len(gradientStops)-1 {
		return gradientStops[len(gradientStops)-1]
	}
	return mixColor(gradientStops[idx], gradientStops[idx+1], scaled-float64(idx))
}

// gradientStrip é a faixa de 1 linha que abre o cabeçalho e cada seção,
// imitando o ::before em gradiente do site.
func gradientStrip(width int) string {
	var b strings.Builder
	for i := 0; i < width; i++ {
		b.WriteString(paintBg(" ", gradientColorAt(i, width)))
	}
	return b.String()
}

// ============================================================================
//  LINHAS DE PERGAMINHO
// ============================================================================

// writePaperLine completa a linha com espaços em pergaminho até 78 colunas e
// encerra o estilo. Assim o "papel" fica sólido mesmo em terminais largos.
func writePaperLine(out io.Writer, content string, visible int) {
	if visible < panelWidth {
		content += paint(strings.Repeat(" ", panelWidth-visible), colInk, colPaperLight)
	}
	fmt.Fprintln(out, content+resetSGR)
}

func printPaperBlank(out io.Writer) {
	writePaperLine(out, "", 0)
}

// paintRegion centraliza o texto em uma região de fundo próprio (usado no
// cabeçalho em cedro). Os espaços ao redor recebem o mesmo fundo.
func paintRegion(text string, width int, fg, bg uint32, attrs ...string) string {
	text = ellipsis(text, width)
	padding := width - runeLen(text)
	left := padding / 2
	right := padding - left
	return paint(strings.Repeat(" ", left), fg, bg) +
		paint(text, fg, bg, attrs...) +
		paint(strings.Repeat(" ", right), fg, bg)
}

func centerWidths(text string, width int) (int, int) {
	padding := width - runeLen(text)
	if padding < 0 {
		padding = 0
	}
	left := padding / 2
	return left, padding - left
}

// centeredInner monta o conteúdo interno (74 colunas) de uma linha de caixa.
func centeredInner(text string, fg uint32, attrs ...string) string {
	text = ellipsis(text, panelInner)
	left, right := centerWidths(text, panelInner)
	return paint(strings.Repeat(" ", left), fg, colPaperLight) +
		paint(text, fg, colPaperLight, attrs...) +
		paint(strings.Repeat(" ", right), fg, colPaperLight)
}

// ============================================================================
//  CAIXAS E PAINÉIS
// ============================================================================

func printBoxBorder(out io.Writer, left, fill, right string, border uint32) {
	line := left + strings.Repeat(fill, panelWidth-2) + right
	fmt.Fprintln(out, paint(line, border, colPaperLight, "1")+resetSGR)
}

// printBoxInner imprime "║ " + conteúdo (74 colunas) + " ║". Se o conteúdo for
// menor que 74, completa com pergaminho.
func printBoxInner(out io.Writer, border uint32, inner string, innerVisible int) {
	if innerVisible < panelInner {
		inner += paint(strings.Repeat(" ", panelInner-innerVisible), colInk, colPaperLight)
	}
	fmt.Fprintln(out,
		paint("║", border, colPaperLight, "1")+
			paint(" ", colInk, colPaperLight)+
			inner+
			paint(" ", colInk, colPaperLight)+
			paint("║", border, colPaperLight, "1")+
			resetSGR,
	)
}

func printInfoRow(out io.Writer, label, value string, link bool) {
	if runeLen(label) > infoLabelWidth {
		label = ellipsis(label, infoLabelWidth)
	}
	labelPart := paint(label, colOxblood, colPaperLight, "1") +
		paint(strings.Repeat(" ", infoLabelWidth-runeLen(label)), colOxblood, colPaperLight) +
		paint(": ", colCedar, colPaperLight)

	maxValue := panelInner - infoLabelWidth - 2
	value = ellipsisMiddle(value, maxValue)
	var valuePart string
	if link {
		valuePart = paint(value, colOxblood, colPaperLight, "4")
	} else {
		valuePart = paint(value, colInk, colPaperLight)
	}
	printBoxInner(out, colCedar, labelPart+valuePart, infoLabelWidth+2+runeLen(value))
}

func printInfoPanel(out io.Writer, banner bannerInfo) {
	printBoxBorder(out, "╔", "═", "╗", colCedar)
	printInfoRow(out, "Plataforma", banner.platform, false)
	printInfoRow(out, "Instalação", banner.root, false)
	printInfoRow(out, "Site", siteURL, true)
	printInfoRow(out, "XMPP", xmppRoom, true)
	printBoxBorder(out, "╚", "═", "╝", colCedar)
}

// ============================================================================
//  CABEÇALHO PRINCIPAL
// ============================================================================

type bannerTextLine struct {
	text  string
	fg    uint32
	attrs []string
}

func printBanner(out io.Writer, banner bannerInfo) {
	fmt.Fprintln(out, gradientStrip(panelWidth)+resetSGR)

	lines := make([]bannerTextLine, len(crestArt))
	set := func(row int, text string, fg uint32, attrs ...string) {
		lines[row] = bannerTextLine{text: text, fg: fg, attrs: attrs}
	}
	set(2, "E  C  O  S    D  E    S  O  S  A  R  I  A", colPaperLight, "1")
	set(3, "──────────────  ◆  ──────────────", colCrest, "1")
	set(4, "Servidor de Ultima Online focado em roleplay,", colPaperMedium)
	set(5, "onde suas ações moldam o mundo.", colPaperMedium)
	set(7, "PATCHER & LAUNCHER  ·  v"+patcherVersion, colCrest, "1")

	for i, crest := range crestArt {
		row := lines[i]
		fg := row.fg
		if fg == 0 {
			fg = colPaperMedium
		}
		var b strings.Builder
		b.WriteString(paint(strings.Repeat(" ", bannerLeftMargin), fg, colCedar))
		b.WriteString(paint(crest, colCrest, colCedar, "1"))
		b.WriteString(paint(strings.Repeat(" ", bannerTextGap), fg, colCedar))
		b.WriteString(paintRegion(row.text, bannerTextWidth, fg, colCedar, row.attrs...))
		b.WriteString(paint(strings.Repeat(" ", bannerRightMargin), fg, colCedar))
		fmt.Fprintln(out, b.String()+resetSGR)
	}

	// "Borda" inferior do cabeçalho: meio bloco em vinho, como os 5px do site.
	fmt.Fprintln(out, paint(strings.Repeat("▄", panelWidth), colOxblood, colPaperLight)+resetSGR)
	printPaperBlank(out)
	printInfoPanel(out, banner)
}

// ============================================================================
//  SEÇÕES, STATUS E PROGRESSO
// ============================================================================

func printSection(out io.Writer, number, total int, title string) {
	printPaperBlank(out)
	fmt.Fprintln(out, gradientStrip(panelWidth)+resetSGR)

	label := fmt.Sprintf("[%d/%d] %s", number, total, title)
	label = ellipsis(label, panelWidth-14)
	dashes := panelWidth - runeLen(label) - 10 // 5 colunas de ornamento de cada lado
	if dashes < 0 {
		dashes = 0
	}
	leftDashes := dashes / 2
	rightDashes := dashes - leftDashes

	var b strings.Builder
	b.WriteString(paint(strings.Repeat("─", leftDashes), colCedar, colPaperLight))
	b.WriteString(paint("  ◆  ", colGold, colPaperLight, "1"))
	b.WriteString(paint(label, colOxblood, colPaperLight, "1"))
	b.WriteString(paint("  ◆  ", colGold, colPaperLight, "1"))
	b.WriteString(paint(strings.Repeat("─", rightDashes), colCedar, colPaperLight))

	writePaperLine(out, b.String(), leftDashes+5+runeLen(label)+5+rightDashes)
}

func printStatus(out io.Writer, tag string, tagColor uint32, format string, args ...any) {
	prefixPlain := "  [" + tag + "] "
	message := fmt.Sprintf(format, args...)
	lines := wrapText(message, panelWidth-runeLen(prefixPlain))
	indent := strings.Repeat(" ", runeLen(prefixPlain))

	for i, line := range lines {
		var b strings.Builder
		if i == 0 {
			b.WriteString(paint(prefixPlain, tagColor, colPaperLight, "1"))
		} else {
			b.WriteString(paint(indent, colInk, colPaperLight))
		}
		b.WriteString(paint(line, colInk, colPaperLight))
		writePaperLine(out, b.String(), runeLen(prefixPlain)+runeLen(line))
	}
}

func printOK(out io.Writer, format string, args ...any) {
	printStatus(out, " OK ", colGreenInk, format, args...)
}

func printInfo(out io.Writer, format string, args ...any) {
	printStatus(out, "INFO", colCedar, format, args...)
}

func printIndented(out io.Writer, indent int, text string, fg uint32, attrs ...string) {
	pad := strings.Repeat(" ", indent)
	for _, line := range wrapText(text, panelWidth-indent) {
		writePaperLine(out,
			paint(pad, colInk, colPaperLight)+paint(line, fg, colPaperLight, attrs...),
			indent+runeLen(line),
		)
	}
}

func printRetryNotice(out io.Writer, label string, failedAttempt, maxAttempts int, err error, delay time.Duration) {
	clearLine(out)
	printStatus(out, "AVISO", colAmberInk, "Falha ao baixar %s: %s", label, redactPatchEndpoint(err.Error()))
	printIndented(out, 10, fmt.Sprintf("Nova tentativa em %s (%d/%d)...", delay, failedAttempt+1, maxAttempts), colCedar)
}

func printManifestLoaded(out io.Writer, manifest *Manifest) {
	message := "Manifesto remoto carregado: " + countNoun(len(manifest.Files), "arquivo", "arquivos")
	if manifest.GeneratedAt != "" {
		if generatedAt, err := time.Parse(time.RFC3339, manifest.GeneratedAt); err == nil {
			message += "  ·  " + generatedAt.UTC().Format("02/01/2006 15:04 UTC")
		}
	}
	printOK(out, "%s.", message)
}

func drawVerifyLine(out io.Writer, index, total int, name string) {
	prefixPlain := fmt.Sprintf("  [ .. ] Verificando Files/ (%d/%d): ", index, total)
	maxName := panelWidth - runeLen(prefixPlain)
	if maxName < 8 {
		maxName = 8
	}
	name = ellipsisMiddle(name, maxName)

	var b strings.Builder
	b.WriteString(paint("  [", colCedar, colPaperLight, "1"))
	b.WriteString(paint(" .. ", colAquaInk, colPaperLight, "1"))
	b.WriteString(paint("] ", colCedar, colPaperLight, "1"))
	b.WriteString(paint(fmt.Sprintf("Verificando Files/ (%d/%d): ", index, total), colInk, colPaperLight))
	b.WriteString(paint(name, colOxblood, colPaperLight, "1"))
	used := runeLen(prefixPlain) + runeLen(name)
	if used < panelWidth {
		b.WriteString(paint(strings.Repeat(" ", panelWidth-used), colInk, colPaperLight))
	}
	fmt.Fprintf(out, "\r\x1b[2K%s%s", b.String(), resetSGR)
}

type progressRenderer struct {
	out      io.Writer
	lastDraw time.Time
}

func newProgressRenderer(out io.Writer) *progressRenderer {
	return &progressRenderer{out: out}
}

func (p *progressRenderer) render(percent int, name string, index, count int, force bool) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	now := time.Now()
	if !force && now.Sub(p.lastDraw) < 60*time.Millisecond {
		return
	}
	p.lastDraw = now
	fmt.Fprintf(p.out, "\r\x1b[2K%s", progressLine(percent, name, index, count))
}

func (p *progressRenderer) finish() {
	fmt.Fprint(p.out, "\n")
}

func progressLine(percent int, name string, index, count int) string {
	filled := percent * progressBarW / 100
	if filled < 0 {
		filled = 0
	}
	if filled > progressBarW {
		filled = progressBarW
	}

	counter := fmt.Sprintf("[%d/%d]", index, count)
	percentText := fmt.Sprintf("%3d%%", percent)
	fixedWidth := 2 + 1 + progressBarW + 1 + 1 + runeLen(percentText) + 2 + runeLen(counter) + 2
	name = ellipsisMiddle(name, panelWidth-fixedWidth)

	var b strings.Builder
	b.WriteString(paint("  ", colInk, colPaperLight))
	b.WriteString(paint("[", colCedar, colPaperLight, "1"))
	for i := 0; i < filled; i++ {
		b.WriteString(paint("█", gradientColorAt(i, progressBarW), colPaperLight))
	}
	if empty := progressBarW - filled; empty > 0 {
		b.WriteString(paint(strings.Repeat("░", empty), colPaperDark, colPaperLight, "1"))
	}
	b.WriteString(paint("]", colCedar, colPaperLight, "1"))
	b.WriteString(paint(" ", colInk, colPaperLight))
	b.WriteString(paint(percentText, colOxblood, colPaperLight, "1"))
	b.WriteString(paint("  ", colInk, colPaperLight))
	b.WriteString(paint(counter, colCedar, colPaperLight))
	b.WriteString(paint("  ", colInk, colPaperLight))
	b.WriteString(paint(name, colInk, colPaperLight, "1"))
	used := fixedWidth + runeLen(name)
	if used < panelWidth {
		b.WriteString(paint(strings.Repeat(" ", panelWidth-used), colInk, colPaperLight))
	}
	return b.String() + resetSGR
}

// ============================================================================
//  SUCESSO E ERRO
// ============================================================================

func printSuccessBox(out io.Writer) {
	printBoxBorder(out, "╔", "═", "╗", colCedar)
	printBoxInner(out, colCedar, "", 0)
	printBoxInner(out, colCedar, centeredInner("SISTEMA PRONTO! INICIANDO ECOS DE SOSARIA...", colOxblood, "1"), panelInner)
	printBoxInner(out, colCedar, centeredInner("“Em Sosaria, suas escolhas definem seu destino.”", colCedar, "3"), panelInner)
	printBoxInner(out, colCedar, "", 0)
	printBoxBorder(out, "╚", "═", "╝", colCedar)
}

func printFatalHelpLine(out io.Writer, label, value string) {
	prefix := fmt.Sprintf("  %-5s ", label+":")
	inner := paint(prefix, colOxblood, colPaperLight, "1") + paint(value, colOxblood, colPaperLight, "4")
	printBoxInner(out, colOxblood, inner, runeLen(prefix)+runeLen(value))
}

func renderFatal(out io.Writer, err error) {
	clearLine(out)
	printPaperBlank(out)

	printBoxBorder(out, "╔", "═", "╗", colOxblood)
	printBoxInner(out, colOxblood,
		paintRegion("FALHA NO PATCHER", panelInner, colPaperLight, colOxblood, "1"),
		panelInner,
	)
	printBoxBorder(out, "╠", "═", "╣", colOxblood)

	for _, line := range wrapText(redactPatchEndpoint(err.Error()), panelInner) {
		printBoxInner(out, colOxblood, paint(line, colInk, colPaperLight), runeLen(line))
	}

	printBoxInner(out, colOxblood, "", 0)
	printBoxInner(out, colOxblood, paint("  Precisa de ajuda?", colOxblood, colPaperLight, "1"), runeLen("  Precisa de ajuda?"))
	printFatalHelpLine(out, "Site", siteURL)
	printFatalHelpLine(out, "XMPP", xmppRoom)
	printBoxInner(out, colOxblood, "", 0)

	printBoxBorder(out, "╠", "═", "╣", colOxblood)
	printBoxInner(out, colOxblood, centeredInner("Pressione ENTER para encerrar...", colCedar, "1"), panelInner)
	printBoxBorder(out, "╚", "═", "╝", colOxblood)
}

// ============================================================================
//  CONTROLE DE TELA
// ============================================================================

func clearLine(out io.Writer) {
	fmt.Fprint(out, "\r\x1b[2K")
}

func clearScreen(out io.Writer) {
	f, ok := out.(*os.File)
	if !ok {
		return
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return
	}
	fmt.Fprint(out, "\x1b[2J\x1b[H")
}

func waitForEnter(in io.Reader) {
	_, _ = bufio.NewReader(in).ReadString('\n')
}

// ============================================================================
//  TEXTO: LARGURA, CORTE, QUEBRA E FORMATOS
// ============================================================================

func runeLen(s string) int {
	return utf8.RuneCountInString(s)
}

func ellipsis(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func ellipsisMiddle(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	remaining := max - 3
	left := remaining / 2
	right := remaining - left
	return string(runes[:left]) + "..." + string(runes[len(runes)-right:])
}

func wrapText(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := make([]string, 0)
	for _, paragraph := range strings.Split(text, "\n") {
		words := strings.Fields(paragraph)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		current := ""
		for _, word := range words {
			for runeLen(word) > width {
				if current != "" {
					lines = append(lines, current)
					current = ""
				}
				runes := []rune(word)
				lines = append(lines, string(runes[:width]))
				word = string(runes[width:])
			}
			switch {
			case word == "":
				continue
			case current == "":
				current = word
			case runeLen(current)+1+runeLen(word) <= width:
				current += " " + word
			default:
				lines = append(lines, current)
				current = word
			}
		}
		if current != "" {
			lines = append(lines, current)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, "")
	}
	return lines
}

func bytePercent(done, total int64) int {
	if total <= 0 {
		return 100
	}
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	return int(float64(done) * 100 / float64(total))
}

func overallPercent(doneBytes, totalBytes int64, completedFiles, totalFiles int) int {
	if totalBytes > 0 {
		if doneBytes < 0 {
			doneBytes = 0
		}
		if doneBytes > totalBytes {
			doneBytes = totalBytes
		}
		return int(float64(doneBytes) * 100 / float64(totalBytes))
	}
	if totalFiles <= 0 {
		return 100
	}
	if completedFiles < 0 {
		completedFiles = 0
	}
	if completedFiles > totalFiles {
		completedFiles = totalFiles
	}
	return completedFiles * 100 / totalFiles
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
