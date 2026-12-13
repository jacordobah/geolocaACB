# Ejecucion con Docker

Desde la raiz del repositorio, inicia MongoDB, la API FastAPI y el servicio GPS
(con su propio Redis) con:

```sh
docker compose up --build
```

Servicios publicados en el host:

- API de rutas y puntos de encuentro: <http://localhost:8000>, documentacion
  interactiva en <http://localhost:8000/docs>.
- GPS: <http://localhost:8079>, atendido por HAProxy en round robin hacia las
  instancias saludables; incluye `GET /health/live` y `GET /health/ready`.
- MongoDB: `localhost:27017`; sus datos se conservan en el volumen `mongo_data`.

GPS mantiene su Redis en la red privada `gps-net`; no publica ese puerto al
host. Sus datos se conservan en el volumen `gps-redis-data`. El contenedor GPS
tambien se conecta a la red externa `acb-net`; el balanceador publica el alias
`geoloca-gps` para que el API Gateway alcance el grupo sin acceder directamente
a una instancia.

El Compose local monta `ACB_TLS_DIR/ca.crt` en GPS para validar su endpoint
HTTPS de readiness y las llamadas salientes HTTPS al API Gateway.

Esta ejecucion de `docker compose up` es para desarrollo local: `acb_mongo_db`
es una sola instancia y `mongo_data` es un volumen local. No proporciona HA ni
debe interpretarse como el despliegue de replica set documentado abajo.

`ACB_GPS_REPLICAS` en `.env` define el numero de copias adicionales de GPS; la
instancia base siempre se ejecuta. El ejemplo usa una copia adicional. El
balanceador descubre las instancias por DNS y tiene 100 destinos configurados
(maximo 99 copias adicionales).

El control administrativo, la lectura de posiciones y la entrega de eventos a
Operaciones siguen deshabilitados por defecto. Para habilitarlos, defina las
variables correspondientes en el entorno o en un `.env` local; consulte
`acb_gps_lo/.env.example` y `acb_gps_lo/docs/despliegue.md`.

Para importar un KMZ:

```sh
curl -F "file=@ruta.kmz" http://localhost:8000/api/v1/imports/kmz
```

La respuesta indica cuantas rutas y puntos se guardaron, junto con el
identificador de la importacion.

Para detener los contenedores sin borrar los datos:

```sh
docker compose down
```

Para borrar tambien los datos persistidos:

```sh
docker compose down --volumes
```

Los Dockerfiles y las dependencias estan en `acb_path_lo/` y `acb_gps_lo/`.
Compose usa cada carpeta como contexto de construccion. El backend de rutas
ejecuta `acb_path_lo.main:app`; GPS ejecuta el binario Go `acb-gps`.

El backend de rutas espera que MongoDB este disponible al iniciar. La API
procesa todos los archivos KML incluidos en el KMZ y guarda cada recorrido en
la coleccion `routes`, con sus coordenadas en geometria GeoJSON `LineString`.
Guarda cada punto en `meeting_points`, con su ubicacion GeoJSON `Point`. Ambos
tipos incluyen el identificador de importacion para relacionar los documentos.

El componente GPS tambien puede desplegarse de forma independiente desde
`acb_gps_lo/` con `docker compose -f compose.yaml up -d`.

## MongoDB HA en Docker Swarm

El despliegue HA es independiente del Compose local y se limita a MongoDB y
`acb_path_lo`; GPS conserva su ciclo de despliegue propio. El stack
`docker-compose.swarm.yml` ejecuta exactamente tres procesos `mongod`
votantes, con identidades estables `mongo-0`, `mongo-1` y `mongo-2`. Cada uno
usa un volumen local distinto y queda fijado a un nodo Linux distinto mediante
la etiqueta `acb.mongo.member`. Nunca cambies estas restricciones por un
volumen compartido ni escales un miembro a varias tareas.

La topologia necesita tres nodos Swarm activos con quorum de manager mantenido
por la infraestructura; se admite la perdida de un miembro de datos y los dos
restantes eligen automaticamente un primary. Los tres miembros estan definidos
directamente en el stack; el bootstrap exige los tres para una inicializacion
nueva y comprueba el quorum efectivo antes de reconciliar el set. Si se pierde
el quorum, MongoDB deja de aceptar escrituras en vez de abrir un nuevo set
divergente.

### Preparar y desplegar

1. Inicializa Docker Swarm y usa tres nodos Linux diferentes. Desde el manager,
   asigna una identidad de miembro a cada nodo:

   ```powershell
   docker node update --label-add acb.mongo.member=0 <nodo-0>
   docker node update --label-add acb.mongo.member=1 <nodo-1>
   docker node update --label-add acb.mongo.member=2 <nodo-2>
   ```

2. `acb-net` debe ser una red overlay Swarm ya existente y compartida con el
   Gateway. El script valida que este activa y que cada identidad este asignada
   a un nodo Linux distinto.
3. La CA y las claves privadas se distribuyen como objetos Swarm (no bind
   mounts dependientes del disco del manager). Crea los objetos una vez, desde
   una ubicacion segura con el material TLS existente:

   ```powershell
   $tls = 'C:\ruta-segura\ACB\tls'
   docker secret create acb-mongo-pem "$tls\mongo.pem"
   docker secret create acb-paths-key "$tls\paths.key"
   docker config create acb-ca-crt "$tls\ca.crt"
   docker config create acb-paths-crt "$tls\paths.crt"
   ```

   El certificado `mongo.pem` debe verificar contra `ca.crt` y contener los
   SAN DNS `mongo-0`, `mongo-1` y `mongo-2`. El inventario compartido
   `gatewayACB/scripts/tls-certificates.tsv` ya incluye estos SAN; emite
   certificados nuevos antes de crear `acb-mongo-pem`. No ejecutes el
   generador normal sobre un directorio con certificados antiguos: el modo
   normal valida SAN y no los reemplaza. Para una rotacion local segura, crea
   un directorio nuevo usando la CA/serial y claves de servicio existentes:

   ```powershell
   $tls = 'C:\ruta-segura\ACB\tls'
   $rotated = 'C:\ruta-segura\ACB\tls-rotated'
   .\gatewayACB\scripts\New-AcbTlsDevCertificates.ps1 -RenewFromDirectory $tls -OutputDirectory $rotated
   ```

   En Linux, usa el script equivalente:

   ```sh
   ./gatewayACB/scripts/new-acb-tls-dev-certificates.sh --renew-from-dir "$tls" --output-dir "$rotated"
   ```

   La salida debe no existir previamente; el script conserva intactos los
   certificados de origen, copia las claves de servicio y emite certificados
   nuevos para el inventario completo. La CA y su archivo de serial permanecen
   en el directorio original; ejecuta una sola rotacion a la vez para mantener
   unicos los seriales. Revisa y rota los objetos Swarm con nombres versionados
   antes de apuntar los servicios al nuevo material. No distribuyas `ca.key` a
   los nodos. La verificacion TLS de MongoDB y PyMongo permanece habilitada; no
   se aceptan certificados ni nombres de host invalidos.
4. Construye y publica la imagen de paths en un registry que puedan consultar
   todos los nodos. Pon la misma referencia en `ACB_PATHS_IMAGE` del `.env`:

   ```powershell
   docker build -t registry.example.org/acb/geoloca-paths:latest .\acb_path_lo
   docker push registry.example.org/acb/geoloca-paths:latest
   ```

5. Copia `.env.example` a `.env`, establece una referencia real
   `ACB_PATHS_IMAGE`; luego despliega desde la raiz:

   ```powershell
   .\swarm\deploy-swarm.ps1
   ```

El script rechaza el despliegue si falta quorum de copias, no hay tres nodos
aptos correctamente etiquetados, falta la red/secret/config Swarm o la imagen
no esta configurada. Los volumenes `mongo-0-data`, `mongo-1-data` y
`mongo-2-data` son del driver local y cada servicio esta anclado al nodo que
posee su volumen. Conserva el nodo, su etiqueta y su volumen juntos al
reiniciar. Comprueba el progreso con `docker stack services geolocaacb` y
`docker service logs geolocaacb_mongo-bootstrap`.

La primera ejecucion inicia `geoloca-rs` solo cuando los tres miembros estan
disponibles. En despliegues posteriores el bootstrap reutiliza la configuracion
existente, espera una eleccion y solo agrega miembros ausentes; no elimina
miembros ni fuerza una reconfiguracion sin quorum. Cada instancia requiere TLS.
`acb_path_lo` usa la URI de replica set, `w=majority` para confirmar escrituras
en quorum, `retryWrites` y 30 segundos de espera de seleccion para permitir una
eleccion, y `MONGO_HISTORY_READ_PREFERENCE=secondaryPreferred`; esta preferencia
se limita a historicos de posiciones GPS. Las consultas de rutas, cambios
recientes y control conservan la preferencia primaria para no tomar decisiones
con datos atrasados. Los historicos pueden provenir de secundarios activos y
ser eventualmente consistentes (no garantizan read-after-write). Si no hay
secundarios aptos, `secondaryPreferred` puede leer del primary.

### Recuperacion

- Si un nodo se desconecta pero conserva su volumen local, restablece ese mismo
  nodo con la misma etiqueta y volumen. Los dos votantes restantes mantienen
  quorum y MongoDB intenta reincorporar el miembro al volver.
- Si se perdio el volumen de un miembro, conserva funcionando dos miembros con
  quorum y confirma primero que el nodo perdido este detenido. Conecta un
  `mongosh` TLS a un miembro sano y a su primary; elimina y vuelve a agregar
  solo la identidad perdida (`rs.remove("mongo-2:27017")` seguido de
  `rs.add("mongo-2:27017")`, ajustando el indice). El miembro nuevo debe iniciar
  con un volumen local vacio y sincronizarse desde el primary. No borres el
  volumen de ningun superviviente.
- Si no hay primary por perdida de quorum, no ejecutes `rs.initiate`,
  `rs.reconfig(..., {force:true})` ni crees volumenes vacios para simular una
  recuperacion. Restaura primero una segunda copia valida del set/volumen o
  recupera desde backups, y solo entonces permite una nueva eleccion.
