// Package testvault generates deterministic synthetic vaults for tests and
// benchmarks: a large, realistic, bilingual vault (Generate) and a vault of
// hostile inputs (Adversarial). It is test support: no package outside tests
// and benchmarks imports it.
package testvault

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Options configures Generate.
type Options struct {
	// Notes is the number of notes. Folders is the number of top-level
	// folders they are spread over (at least 1). Seed makes the vault
	// reproducible: the same Options always write the same bytes.
	Notes, Folders int
	Seed           uint64
	// Linked false writes plain prose only: no links, no frontmatter and no
	// attachments.
	Linked bool
}

// Stats describes what Generate wrote.
type Stats struct {
	// Notes is the number of notes written. Links counts every link
	// occurrence (body wikilinks, embeds and links inside relations).
	// Ghosts is the number of distinct unresolved targets that are linked.
	Notes, Links, Ghosts int
	// Bytes is the total size of the notes (attachments excluded).
	Bytes int64
	// Hubs holds the vault-relative, slash-separated paths of the notes with
	// 500 or more distinct linking notes, most linked first.
	Hubs []string
}

const (
	hubBacklinks    = 500
	ghostPool       = 300
	attachmentCount = 50
	distinctTerms   = 30000
	projectCount    = 20
	tagCount        = 200
	// prefProb is the chance a link follows preferential attachment (a
	// random earlier link endpoint) instead of a uniform pick.
	prefProb = 0.85
	// hubProb is the chance a link goes to one of a few designated hubs
	// (Zipf over them), which is what gives the vault notes with hundreds
	// of backlinks: pure preferential attachment from a uniform start only
	// reaches a few dozen.
	hubProb = 0.08
)

var (
	projectNames = [projectCount]string{
		"atlas", "boreal", "cobalt", "delta", "ember", "fjord", "granite", "harbor", "iris", "juniper",
		"kestrel", "lumen", "meridian", "nimbus", "orchid", "prisma", "quartz", "raven", "solstice", "tundra",
	}
	typeNames   = [...]string{"decision", "meeting", "reference", "project", "journal", "idea"}
	statusNames = [...]string{"draft", "active", "done", "archived"}
	relNames    = [...]string{"supersedes", "depends_on", "related", "derived_from"}
	syllables   = [...]string{
		"ba", "ko", "ri", "tu", "ne", "so", "la", "mi", "ve", "do", "pa", "gi", "xe", "zu", "fo", "hy",
		"qua", "bre", "tro", "sli", "cra", "plo", "gru", "sne",
	}
)

// Generate writes a deterministic vault under root and returns what it
// wrote. Notes are named note00000.md... and live in folder00... . With
// Linked, 12% of the notes have frontmatter (3% of all notes also have
// typed relations) and every note has 3 to 10 wikilinks chosen by
// preferential attachment, so a few hubs collect hundreds of backlinks; 2%
// of the links point to names that do not exist and 1% to attachments.
func Generate(tb testing.TB, root string, o Options) Stats {
	tb.Helper()
	if o.Folders < 1 {
		o.Folders = 1
	}
	rng := rand.New(rand.NewPCG(o.Seed, 0x9e3779b97f4a7c15))
	vocab := newVocab()
	words := newZipf(len(vocab), 1.05)
	tags := newZipf(tagCount, 1.1)

	st := Stats{}
	if o.Linked && o.Notes > 0 {
		dir := filepath.Join(root, "attachments")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		for a := 0; a < attachmentCount; a++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("img%03d.png", a)), []byte{0x89, 'P', 'N', 'G', byte(a)}, 0o644); err != nil {
				tb.Fatal(err)
			}
		}
	}
	for f := 0; f < o.Folders && f < o.Notes; f++ {
		if err := os.MkdirAll(filepath.Join(root, folderName(f)), 0o755); err != nil {
			tb.Fatal(err)
		}
	}

	// pool holds one entry per note, then one per chosen link target:
	// drawing from it picks a note with probability proportional to
	// 1 + its in-links (preferential attachment).
	pool := make([]int32, o.Notes, o.Notes*8)
	for i := range pool {
		pool[i] = int32(i)
	}
	lastFrom := make([]int32, o.Notes) // dedupes backlink counting per source
	for i := range lastFrom {
		lastFrom[i] = -1
	}
	inbound := make([]int32, o.Notes)
	ghostSeen := make(map[int]struct{})

	hubs := make([]int, max(3, o.Notes/1000))
	for k := range hubs {
		hubs[k] = (k + 1) * o.Notes / (len(hubs) + 1)
	}
	hubRank := newZipf(len(hubs), 1)

	pickNote := func(from int) int {
		for try := 0; try < 4; try++ {
			var t int
			if r := rng.Float64(); r < hubProb {
				t = hubs[hubRank.draw(rng)]
			} else if r < hubProb+prefProb*(1-hubProb) {
				t = int(pool[rng.IntN(len(pool))])
			} else {
				t = rng.IntN(o.Notes)
			}
			if t != from || o.Notes == 1 {
				return t
			}
		}
		return (from + 1) % o.Notes
	}
	// link returns one link in wikilink syntax for note from.
	link := func(from int) string {
		r := rng.Float64()
		st.Links++
		switch {
		case r < 0.02:
			g := rng.IntN(ghostPool)
			ghostSeen[g] = struct{}{}
			return fmt.Sprintf("[[ghost%03d]]", g)
		case r < 0.03:
			return fmt.Sprintf("![[img%03d.png]]", rng.IntN(attachmentCount))
		}
		t := pickNote(from)
		pool = append(pool, int32(t))
		if lastFrom[t] != int32(from) {
			lastFrom[t] = int32(from)
			inbound[t]++
		}
		if rng.IntN(8) == 0 {
			return fmt.Sprintf("[[%s|%s]]", noteName(t), vocab[words.draw(rng)])
		}
		return "[[" + noteName(t) + "]]"
	}

	var sb strings.Builder
	for i := 0; i < o.Notes; i++ {
		sb.Reset()
		hasFM := o.Linked && rng.Float64() < 0.12
		hasRel := hasFM && rng.Float64() < 0.25
		if hasFM {
			writeFrontmatter(&sb, rng, vocab, words, tags, i, hasRel, link)
		}
		fmt.Fprintf(&sb, "# Note %d %s\n\n", i, vocab[words.draw(rng)])
		size := 500 + rng.IntN(2501)
		var linkCount int
		if o.Linked {
			linkCount = 3 + rng.IntN(8)
		}
		body := genBody(rng, vocab, words, size-sb.Len())
		writeWithLinks(&sb, rng, body, linkCount, func() string { return link(i) })

		content := sb.String()
		p := filepath.Join(root, folderName(i%o.Folders), noteName(i)+".md")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
		st.Notes++
		st.Bytes += int64(len(content))
	}
	st.Ghosts = len(ghostSeen)
	for i, n := range inbound {
		if n >= hubBacklinks {
			st.Hubs = append(st.Hubs, relPath(i, o.Folders))
		}
	}
	sort.SliceStable(st.Hubs, func(a, b int) bool {
		na, nb := inbound[noteIndex(st.Hubs[a])], inbound[noteIndex(st.Hubs[b])]
		if na != nb {
			return na > nb
		}
		return st.Hubs[a] < st.Hubs[b]
	})
	return st
}

func folderName(f int) string { return fmt.Sprintf("folder%02d", f) }
func noteName(i int) string   { return fmt.Sprintf("note%05d", i) }
func relPath(i, folders int) string {
	return path.Join(folderName(i%folders), noteName(i)+".md")
}

// noteIndex parses the note number back out of a path made by relPath.
func noteIndex(p string) int {
	var n int
	base := strings.TrimSuffix(path.Base(p), ".md")
	if _, err := fmt.Sscanf(strings.TrimPrefix(base, "note"), "%d", &n); err != nil {
		return 0
	}
	return n
}

func writeFrontmatter(sb *strings.Builder, rng *rand.Rand, vocab []string, words, tags *zipf, i int, rel bool, link func(int) string) {
	sb.WriteString("---\n")
	fmt.Fprintf(sb, "title: %s %s %d\n", capitalize(vocab[words.draw(rng)]), vocab[words.draw(rng)], i)
	fmt.Fprintf(sb, "project: %s\n", projectNames[rng.IntN(projectCount)])
	fmt.Fprintf(sb, "type: %s\n", typeNames[rng.IntN(len(typeNames))])
	fmt.Fprintf(sb, "status: %s\n", statusNames[rng.IntN(len(statusNames))])
	// updated spreads over two years starting 2024-12-01.
	day := rng.IntN(730)
	y, m, d := civil(day)
	fmt.Fprintf(sb, "updated: %04d-%02d-%02d\n", y, m, d)
	n := 1 + rng.IntN(4)
	seen := make(map[int]struct{}, n)
	var tl []string
	for len(tl) < n {
		t := tags.draw(rng)
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		tl = append(tl, fmt.Sprintf("topic%03d", t))
	}
	fmt.Fprintf(sb, "tags: [%s]\n", strings.Join(tl, ", "))
	if rel {
		sb.WriteString("relations:\n")
		a := relNames[rng.IntN(len(relNames))]
		fmt.Fprintf(sb, "  %s: \"%s\"\n", a, link(i))
		b := relNames[rng.IntN(len(relNames))]
		for b == a {
			b = relNames[rng.IntN(len(relNames))]
		}
		fmt.Fprintf(sb, "  %s:\n    - \"%s\"\n    - \"%s\"\n", b, link(i), link(i))
	}
	sb.WriteString("---\n\n")
}

// civil converts a day offset from 2024-12-01 into a year, month and day
// (days per month fixed at the real calendar of 2024-2026).
func civil(off int) (y, m, d int) {
	y, m, d = 2024, 12, 1
	dim := func(y, m int) int {
		switch m {
		case 2:
			if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
				return 29
			}
			return 28
		case 4, 6, 9, 11:
			return 30
		}
		return 31
	}
	for ; off > 0; off-- {
		d++
		if d > dim(y, m) {
			d = 1
			m++
			if m > 12 {
				m = 1
				y++
			}
		}
	}
	return y, m, d
}

// genBody returns sentences of prose totalling about size bytes.
func genBody(rng *rand.Rand, vocab []string, words *zipf, size int) []string {
	var out []string
	var sb strings.Builder
	total := 0
	for total < size {
		sb.Reset()
		if rng.IntN(12) == 0 {
			sb.WriteString("\n## ")
			sb.WriteString(capitalize(vocab[words.draw(rng)]))
			sb.WriteByte(' ')
			sb.WriteString(vocab[words.draw(rng)])
			sb.WriteString("\n\n")
		}
		n := 6 + rng.IntN(9)
		for w := 0; w < n; w++ {
			var word string
			if rng.IntN(100) < 8 {
				// A rare term: skewed towards low ids, but the whole pool
				// is reached, giving about distinctTerms terms overall.
				u := rng.Float64()
				word = rareTerm(int(float64(distinctTerms-len(vocab)) * u * u))
			} else {
				word = vocab[words.draw(rng)]
			}
			if w == 0 {
				word = capitalize(word)
			} else {
				sb.WriteByte(' ')
			}
			sb.WriteString(word)
		}
		sb.WriteByte('.')
		if rng.IntN(4) == 0 {
			sb.WriteString("\n\n")
		} else {
			sb.WriteByte(' ')
		}
		s := sb.String()
		out = append(out, s)
		total += len(s)
	}
	return out
}

// writeWithLinks writes sentences, inserting n link sentences at random
// positions.
func writeWithLinks(sb *strings.Builder, rng *rand.Rand, body []string, n int, link func() string) {
	at := make([]int, n)
	for k := range at {
		at[k] = rng.IntN(len(body) + 1)
	}
	sort.Ints(at)
	k := 0
	for i := 0; i <= len(body); i++ {
		for ; k < n && at[k] == i; k++ {
			switch rng.IntN(3) {
			case 0:
				sb.WriteString("See " + link() + ". ")
			case 1:
				sb.WriteString("Related: " + link() + ". ")
			default:
				sb.WriteString("Ver " + link() + " para más contexto. ")
			}
		}
		if i < len(body) {
			sb.WriteString(body[i])
		}
	}
	sb.WriteByte('\n')
}

// rareTerm returns a unique pronounceable ASCII term for id: syllables in
// base len(syllables), at least three syllables long.
func rareTerm(id int) string {
	var sb strings.Builder
	n := id + len(syllables)*len(syllables)*len(syllables)
	for n > 0 {
		sb.WriteString(syllables[n%len(syllables)])
		n /= len(syllables)
	}
	return sb.String()
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-32) + s[1:]
}

// zipf draws ranks in [0, n) with probability proportional to 1/(rank+1)^s.
type zipf struct{ cdf []float64 }

func newZipf(n int, s float64) *zipf {
	z := &zipf{cdf: make([]float64, n)}
	sum := 0.0
	for i := range z.cdf {
		sum += 1 / math.Pow(float64(i+1), s)
		z.cdf[i] = sum
	}
	for i := range z.cdf {
		z.cdf[i] /= sum
	}
	return z
}

func (z *zipf) draw(rng *rand.Rand) int {
	i := sort.SearchFloat64s(z.cdf, rng.Float64())
	if i >= len(z.cdf) {
		i = len(z.cdf) - 1
	}
	return i
}

// newVocab returns about 400 English and Spanish words, interleaved so both
// languages carry head and tail weight under the Zipf draw.
func newVocab() []string {
	en := strings.Fields(englishWords)
	es := strings.Fields(spanishWords)
	out := make([]string, 0, len(en)+len(es))
	for i := 0; i < len(en) || i < len(es); i++ {
		if i < len(es) {
			out = append(out, es[i])
		}
		if i < len(en) {
			out = append(out, en[i])
		}
	}
	return out
}

const englishWords = `the and with note system design token refresh session login password server client request response error
cache index search query graph vault memory agent model decision project meeting review release build deploy test
bug fix feature plan task owner status draft active archived done risk issue idea journal reference summary context
goal scope budget limit cap page cursor result filter folder file path link backlink orphan hub chain cycle
update remove create delete read write patch section heading title alias tag type date time week month year
team user group role access policy secret key value config option flag default timeout retry queue worker job
service handler route method schema field record table row column store disk network latency throughput
metric alert incident outage backup restore migration rollback version branch commit merge pull push remote
local cloud region zone cluster node pod container image volume stream event message topic channel
document wiki lesson pattern rule convention template example snippet draft outline review feedback
quality speed memory secure public private shared global scoped bounded stable flaky random seed
weight score rank match term word text line block code language tool prompt window budget
energy storm power grid outage recovery island coast hurricane`

const spanishWords = `el la de que y en un una para con por los las del al se su es no más como pero sus este esta
apagón decisión año nota sistema diseño ficha sesión contraseña servidor cliente solicitud respuesta
error caché índice búsqueda consulta grafo bóveda memoria agente modelo proyecto reunión revisión
lanzamiento compilación despliegue prueba fallo arreglo función plan tarea responsable estado borrador
activo archivado hecho riesgo problema idea diario referencia resumen contexto objetivo alcance
presupuesto límite página cursor resultado filtro carpeta archivo ruta enlace retroenlace huérfano
centro cadena ciclo actualizar eliminar crear borrar leer escribir sección encabezado título alias
etiqueta tipo fecha tiempo semana mes equipo usuario grupo rol acceso política secreto clave valor
configuración opción bandera tiempo espera reintento cola trabajador servicio manejador ruta método
esquema campo registro tabla fila columna almacén disco red latencia rendimiento métrica alerta
incidente caída respaldo restauración migración versión rama cambio fusión remoto local nube región
zona clúster nodo contenedor imagen volumen flujo evento mensaje tema canal documento lección patrón
regla convención plantilla ejemplo fragmento esquema comentario calidad velocidad seguro público
privado compartido global estable aleatorio semilla peso puntuación rango coincidencia término palabra
texto línea bloque código lenguaje herramienta ventana energía tormenta potencia red recuperación
isla costa huracán señal también después antes aquí allí cómo cuándo dónde qué quién país niño
pequeño montaña canción corazón razón lección comunicación información organización operación
atención evaluación explicación situación solución nación estación población`
