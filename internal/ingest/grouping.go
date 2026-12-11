package ingest

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/intake-es/mothlog/internal/event"
)

const maxTitle = 200

// GroupingVersion es la versión de la agrupación con la que se abren los
// issues nuevos. Cada issue guarda la suya en issues.grouping_version.
//
//   - 1: fichero (o módulo) y función de cada fotograma tal como llegan; una
//     excepción sin fotogramas, por su tipo.
//   - 2: en los fotogramas traducidos con un source map, el fichero original y
//     la función original que da el mapa; sin mapa, el nombre del bundle sin su hash; una
//     excepción sin fotogramas, por su tipo y su mensaje normalizado.
//
// Al cambiar el algoritmo se sube la versión y se deja la anterior como
// estaba: un evento busca su issue con la huella de la versión actual y, si
// no hay ninguno, con la de las anteriores, así que mejorar la agrupación no
// parte los issues que ya existen.
const GroupingVersion = 2

// Grouping es lo que decide a qué issue va un evento y cómo se ve.
type Grouping struct {
	// Fingerprint es la huella con la versión actual, la que lleva el issue si
	// lo abre este evento.
	Fingerprint string
	// Version es la versión de Fingerprint.
	Version int
	// Previous son las huellas que darían las versiones anteriores, de la más
	// nueva a la más vieja, sin repetir ni la actual.
	Previous []string
	Title    string
	Culprit  string
	Type     string
}

// Fingerprints son las huellas con las que se busca el issue del evento, en
// el orden en que se buscan.
func (g Grouping) Fingerprints() []string {
	return append([]string{g.Fingerprint}, g.Previous...)
}

func Group(ev *event.Event) Grouping {
	return groupWith(ev, GroupingVersion)
}

// groupWith agrupa con la versión v como la actual; los tests la usan para
// abrir issues como lo hacía una versión anterior.
func groupWith(ev *event.Event, v int) Grouping {
	g := Grouping{Fingerprint: fingerprint(ev, v), Version: v, Culprit: culprit(ev)}
	for old := v - 1; old >= 1; old-- {
		fp := fingerprint(ev, old)
		if fp != g.Fingerprint && !slices.Contains(g.Previous, fp) {
			g.Previous = append(g.Previous, fp)
		}
	}
	if exc := thrown(ev); exc != nil {
		g.Type = exc.Type
		switch {
		case exc.Type != "" && exc.Value != "":
			g.Title = exc.Type + ": " + exc.Value
		case exc.Type != "":
			g.Title = exc.Type
		case exc.Value != "":
			g.Title = exc.Value
		default:
			g.Title = ev.Message
		}
	} else {
		g.Title = ev.Message
	}
	if g.Title == "" {
		g.Title = "(no message)"
	}
	g.Title = truncate(g.Title, maxTitle)
	return g
}

// thrown es la última excepción de la cadena, la que se lanzó.
func thrown(ev *event.Event) *event.Exception {
	if len(ev.Exceptions) == 0 {
		return nil
	}
	return &ev.Exceptions[len(ev.Exceptions)-1]
}

func fingerprint(ev *event.Event, version int) string {
	def := defaultFingerprint(ev, version)
	if len(ev.Fingerprint) == 0 || (len(ev.Fingerprint) == 1 && isDefault(ev.Fingerprint[0])) {
		return def
	}
	parts := []string{"custom"}
	for _, v := range ev.Fingerprint {
		if isDefault(v) {
			v = def
		}
		parts = append(parts, v)
	}
	return hash(parts)
}

func isDefault(v string) bool {
	return strings.ReplaceAll(v, " ", "") == "{{default}}"
}

// defaultFingerprint es la huella {{default}} de la versión dada. Lo que da
// una versión ya publicada no se cambia: los issues abiertos con ella se
// buscan por esa huella.
func defaultFingerprint(ev *event.Event, version int) string {
	exc := thrown(ev)
	if exc == nil {
		return hash([]string{"message", ev.Logger, NormalizeMessage(ev.Message)})
	}
	parts := []string{"exception", exc.Type}
	frames := groupingFrames(exc.Frames)
	if version == 1 {
		for _, f := range frames {
			parts = append(parts, frameLocation(f), f.Function)
		}
		return hash(parts)
	}
	if len(frames) == 0 {
		// Un número impar de partes: no coincide con ninguna huella con fotogramas.
		msg := exc.Value
		if msg == "" {
			msg = ev.Message
		}
		return hash(append(parts, NormalizeMessage(msg)))
	}
	for _, f := range frames {
		if f.Minified != nil {
			parts = append(parts, f.Filename, f.OriginalFunction)
		} else {
			parts = append(parts, unhashedLocation(f), f.Function)
		}
	}
	return hash(parts)
}

var (
	// reBundleHash es el hash de 8 caracteres que esbuild, Rollup y Vite ponen
	// al final del nombre (main-3TO43VUM, index-D-a1Bc_9); reBundleHashLong,
	// uno más largo separado del resto, como el contenthash de webpack
	// (main.3f2a1b9c4d5e6f708192).
	reBundleHash     = regexp.MustCompile(`^(.*[^-._])[-.]([A-Za-z0-9_-]{8})$`)
	reBundleHashLong = regexp.MustCompile(`^(.*[^-._])[-.]([A-Za-z0-9_]{8,64})$`)
	reBundleExt      = regexp.MustCompile(`((?:\.(?:chunk|bundle|min))*\.[mc]?js)$`)
)

// unhashedLocation es frameLocation sin lo que cambia de un build a otro en
// un fichero .js: la query, el fragmento y el hash del nombre del bundle.
func unhashedLocation(f event.Frame) string {
	if f.Module != "" {
		return f.Module
	}
	loc := f.Filename
	if i := strings.IndexAny(loc, "?#"); i >= 0 {
		loc = loc[:i]
	}
	dir, base := "", loc
	if i := strings.LastIndex(loc, "/"); i >= 0 {
		dir, base = loc[:i+1], loc[i+1:]
	}
	ext := reBundleExt.FindString(base)
	if ext == "" {
		return f.Filename
	}
	stem := strings.TrimSuffix(base, ext)
	for _, re := range []*regexp.Regexp{reBundleHash, reBundleHashLong} {
		if m := re.FindStringSubmatch(stem); m != nil && looksLikeHash(m[2]) {
			return dir + m[1] + ext
		}
	}
	return dir + base
}

var (
	// reHexHash es un hash hexadecimal con algún dígito, como el de webpack.
	reHexHash = regexp.MustCompile(`^[0-9a-f]*[0-9][0-9a-f]*$`)
	// reWord es un nombre escrito a mano: palabras en camelCase o PascalCase
	// (Settings, DataGrid, userList) con un número al final o sin él.
	reWord = regexp.MustCompile(`^[A-Za-z][a-z]+(?:[A-Z][a-z]+)*[0-9]*$`)
	// reWordPart es cada palabra de un nombre con forma de reWord.
	reWordPart = regexp.MustCompile(`[A-Za-z][a-z]*`)
)

// isWord dice si s tiene forma de nombre escrito a mano: la de reWord, y
// con alguna vocal en cada palabra, salvo una sigla de 3 o 4 letras sin vocal
// delante de una segunda y última palabra que sí la tenga (HtmlView, BtnGroup,
// SvgIcons). Un hash de Rollup de 8 caracteres tiene forma de reWord en un
// 2,5 % de los builds (Bxyzqwae); con la regla de la vocal, en un 0,8 %
// (Bxyzqwae sigue pareciendo una palabra, Kdjwmqzb ya no). Ese
// resto es un límite conocido: en esos builds, un .js sin source map conserva
// el hash y su error abre otro issue.
func isWord(s string) bool {
	if !reWord.MatchString(s) {
		return false
	}
	words := reWordPart.FindAllString(s, -1)
	hasVowel := func(w string) bool { return strings.ContainsAny(w, "aeiouyAEIOUY") }
	if len(words) == 2 && !hasVowel(words[0]) && len(words[0]) >= 3 && len(words[0]) <= 4 && hasVowel(words[1]) {
		return true
	}
	for _, w := range words {
		if !hasVowel(w) {
			return false
		}
	}
	return true
}

// looksLikeHash dice si un trozo del nombre parece un hash y no una palabra:
// hexadecimal de 8 o más caracteres con algún dígito, o de 8 justos, como los
// de esbuild y Rollup, con alguna mayúscula, dígito, - o _ y sin forma de
// palabra (isWord). Así Settings, DataGrid, HtmlView o middlewareV2 se quedan
// en el nombre.
// Un nombre de 8 mayúsculas (SETTINGS) se toma por hash: los de esbuild son
// así sin dígitos en uno de cada cinco builds.
func looksLikeHash(s string) bool {
	if len(s) >= 8 && reHexHash.MatchString(s) {
		return true
	}
	return len(s) == 8 && !isWord(s) &&
		strings.ContainsFunc(s, func(r rune) bool { return (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || r == '-' || r == '_' })
}

// groupingFrames son los fotogramas in_app, o todos si no hay ninguno.
func groupingFrames(frames []event.Frame) []event.Frame {
	var app []event.Frame
	for _, f := range frames {
		if isInApp(f) {
			app = append(app, f)
		}
	}
	if len(app) == 0 {
		return frames
	}
	return app
}

func isInApp(f event.Frame) bool { return f.InApp != nil && *f.InApp }

func frameLocation(f event.Frame) string {
	if f.Module != "" {
		return f.Module
	}
	return f.Filename
}

func culprit(ev *event.Event) string {
	if exc := thrown(ev); exc != nil {
		for i := len(exc.Frames) - 1; i >= 0; i-- {
			if f := exc.Frames[i]; isInApp(f) {
				return truncate(frameLocation(f)+" in "+f.FunctionName(), maxTitle)
			}
		}
	}
	return truncate(ev.Transaction, maxTitle)
}

func hash(parts []string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

var (
	reUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reAlnum  = regexp.MustCompile(`[0-9A-Za-z]+`)
	reNumber = regexp.MustCompile(`\d+(?:\.\d+)?`)
)

// NormalizeMessage cambia por marcadores lo que varía entre dos envíos del
// mismo log: UUIDs, tramos hexadecimales de 8 o más caracteres y números.
func NormalizeMessage(m string) string {
	m = reUUID.ReplaceAllString(m, "<uuid>")
	m = reAlnum.ReplaceAllStringFunc(m, func(s string) string {
		if isHexRun(s) {
			return "<hex>"
		}
		return s
	})
	return reNumber.ReplaceAllString(m, "<n>")
}

// isHexRun deja fuera los tramos solo de dígitos, que son números: si no, un
// valor que pasa de 7 a 8 cifras cambiaría de marcador y partiría el issue.
func isHexRun(s string) bool {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if len(s) < 8 {
		return false
	}
	letter := false
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			letter = true
		default:
			return false
		}
	}
	return letter
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
