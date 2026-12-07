# Pruebas con SDKs de verdad

`go run ./tools/sdks <sdk>...` prueba un SDK de Sentry real contra mothlog, sin instalar su lenguaje: solo hacen falta Go y Docker en Linux. La CI lo ejecuta en el job `sdks`, un SDK por entrada de su `matrix`.

Para cada SDK:

1. Compila mothlog y lo arranca en `127.0.0.1`, en un puerto libre, con un fichero de SQLite en un directorio temporal.
2. Crea un proyecto con el nombre del SDK y un token de la API.
3. Construye la imagen de `tools/sdks/<sdk>/Dockerfile` y la ejecuta con `--network host` y `SENTRY_DSN` con el DSN del proyecto.
4. Lee con la API lo que se guardó y lo compara con `tools/sdks/<sdk>/esperado.json`. Cada comprobación sale como `OK` o `MAL`; si alguna falla, acaba con error y la lista.

Con `-salida dir`, deja en `dir/<sdk>/` cada respuesta de la API que ha leído (`issues.json`, `issue-N.json`, `issue-N-tags.json`, `release.json`), para ver qué mandó el SDK.

## Añadir un lenguaje

Una carpeta `tools/sdks/<lenguaje>-<framework>/` con:

- **`Dockerfile`**: la app mínima con el SDK. Al ejecutarse, lee `SENTRY_DSN`, provoca sus casos, espera a que el SDK mande lo pendiente (su `flush` o `close`) y acaba con 0; si algo no va como espera, con otro código.
- **Los ficheros de dependencias con las versiones fijadas** (`Gemfile.lock`, `requirements.txt`, `package-lock.json`…) y la imagen base fijada por digest.
- **`esperado.json`**: lo que tiene que quedar guardado.

Y después:

- Su nombre en `matrix.sdk` del job `sdks` de `.github/workflows/ci.yml`.
- Su entrada en `.github/dependabot.yml`, con su ecosistema y su directorio, y otra `docker` para la imagen.
- Su sección en `docs/sdks.md`: qué funciona y qué no.

Los casos de cada app son los mismos: un error sin capturar en una petición; un mensaje a mano; un error sin capturar con usuario y etiquetas, que va el primero para comprobar que no pasan a las peticiones siguientes; y todo con una release y un entorno.

### esperado.json

```json
{
  "sdk": "sentry.ruby",
  "release": "shop@1.4.0",
  "environment": "production",
  "sessions": {"total": 3, "errored": 2, "crashed": 0},
  "issues": [
    {
      "title": "KeyError: key not found: \"enterprise\" (KeyError)",
      "culprit": "Hash in fetch",
      "level": "error",
      "in_app": ["app/controllers/accounts_controller.rb in upgrade", "app/controllers/accounts_controller.rb in fetch"],
      "user": {"id": "42", "email": "ana@example.com"},
      "tags": {"plan": "pro"}
    }
  ]
}
```

- `sdk`: el `sdk.name` de los eventos, o su prefijo (`sentry.ruby` vale para `sentry.ruby.rails`).
- `release` y `environment`: los de todos los eventos. La release tiene que existir, con todos los issues como nuevos y todos los eventos.
- `sessions`: las sesiones que cuenta la release; sin él, no se miran.
- `issues`: todos los issues del proyecto, cada uno con un evento, buscados por título. `in_app` son los fotogramas `in_app` de la excepción lanzada, del más externo al que falló, como `fichero in función` (`[]` si no hay excepción); los demás tienen que traer `in_app` falso. Con `user`, el evento trae esos campos y el issue cuenta un usuario; sin él, ninguno. Las `tags` tienen que estar en el evento y en las etiquetas del issue, y no en los eventos de los otros issues. Con `mechanism`, la excepción lanzada trae ese tipo de mecanismo y, con `handled`, ese valor; `breadcrumbs` son categorías que tienen que estar entre las del evento.

## ruby-rails

Una app Rails 8.1 mínima (`railties` y `actionpack`, sin base de datos) con `sentry-ruby` y `sentry-rails`, en `production`. `enviar.rb` arranca la app y le hace tres peticiones con `Rack::MockRequest`, que pasan por toda la pila de middleware de Rails, la de `sentry-rails` incluida. Lo que se encontró está en [Ruby and Rails](../../docs/sdks.md#ruby-and-rails).

Para regenerar `Gemfile.lock` sin Ruby en la máquina:

```sh
cd tools/sdks/ruby-rails
docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp -v "$PWD":/app -w /app ruby:4.0-slim bundle lock
```
