package testvault

import "strings"

// newVocab returns the English and Spanish head vocabulary: the two lists
// interleaved (Spanish first) with duplicates removed, first occurrence wins.
func newVocab() []string {
	en := strings.Fields(englishWords)
	es := strings.Fields(spanishWords)
	out := make([]string, 0, len(en)+len(es))
	seen := make(map[string]struct{}, len(en)+len(es))
	add := func(w string) {
		if _, dup := seen[w]; !dup {
			seen[w] = struct{}{}
			out = append(out, w)
		}
	}
	for i := 0; i < len(en) || i < len(es); i++ {
		if i < len(es) {
			add(es[i])
		}
		if i < len(en) {
			add(en[i])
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
