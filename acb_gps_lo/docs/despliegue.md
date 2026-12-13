# Despliegue independiente con Docker

## Catálogo local opcional

`compose.yaml` monta `./config/tracking-policies.yaml` en `/etc/acb-gps/tracking-policies.yaml` como solo lectura. El binario sólo lo carga si `GPS_POLICIES_FILE` tiene esa ruta. Por defecto la variable está vacía; el YAML incluido es sintético y **no autoriza seguimientos reales**. Si se configura, el archivo debe existir y ser válido; el arranque también comprueba en Redis la huella histórica de cada ID, por lo que requiere Redis disponible. Para publicar otra revisión, edite el archivo montado y reinicie controladamente sólo Go, sin recompilar ni reiniciar Redis. Consulte [políticas YAML](politicas-yaml.md). Control se registra únicamente con `GPS_CONTROL_API_ENABLED=true` y las dependencias de seguridad completas.

Para desarrollo local, `docker compose -f compose.yaml up --build` ejecuta Redis primario y dos replicas con volumenes independientes. El Compose integrado de `geolocaACB` usa este modo. `compose.swarm.yaml` tambien declara los tres nodos Redis con volumenes locales independientes. Antes del despliegue, etiqueta tres nodos Swarm distintos para fijar cada volumen a su propietario:

```sh
docker node update --label-add gps-redis-primary=true <nodo-primario>
docker node update --label-add gps-redis-replica-1=true <nodo-replica-1>
docker node update --label-add gps-redis-replica-2=true <nodo-replica-2>
```

Reemplaza los nombres entre angulos por nodos distintos. Sin esas etiquetas las tareas Redis quedan pendientes; no elimines las restricciones de placement porque un volumen local en otro nodo estaria vacio. La configuracion local y el procedimiento de failover estan en [../../../DATABASE_REPLICATION.md](../../../DATABASE_REPLICATION.md).

En Swarm, si falla el primario Redis, fencea primero su nodo. Promueve el
miembro sincronizado con `docker exec <id-del-contenedor-replica> redis-cli
REPLICAOF NO ONE`; obtén el ID con `docker ps` filtrando la etiqueta
`com.docker.swarm.service.name=acb-gps-lo_acb_gps_redis_replica_1` (ajusta el
nombre si el stack tiene otro nombre). Actualiza las variables de rol y los
endpoints descritos en la guia de replicacion y vuelve a ejecutar
`docker stack deploy` con ambos archivos Compose. El endpoint de la app y el
upstream de las otras replicas deben cambiar en el mismo despliegue.

La aplicación tiene una instancia base y copias adicionales de GPS controladas por `ACB_GPS_REPLICAS` (por defecto, una). Una tarea HAProxy distribuye conexiones TCP con TLS passthrough hacia backends saludables. Si cae el proxy, se pierde temporalmente la entrada hasta que Swarm lo reinicie o reprograme. El puerto `GPS_HOST_PORT` se publica mediante ingress; restrínjalo con firewall o use solo la red privada de Gateway. `GET http://<nodo>:8079/health/live` comprueba el proceso y `/health/ready` comprueba que Redis de escritura responda. Readiness no comprueba Python ni Operaciones.

Cada nodo Redis local conserva AOF (`appendfsync always`) y `maxmemory-policy noeviction`; AOF y replicacion no son backup. `REDIS_MAXMEMORY=512mb` es solo un valor inicial. Mida memoria, espacio y latencia, y mantenga respaldos externos. Una falla del primario requiere promocion manual; la perdida de volumen puede requerir restauracion.

GPS se conecta a Redis sin TLS en la red privada del stack; el certificado CA sigue usándose para HTTPS entre servicios. Redis no publica puertos al host ni requiere certificados o secretos propios.

Para la integración HTTP, configure `GPS_GATEWAY_BASE_URL` con el **origen HTTP(S) del Gateway alcanzable desde el contenedor GPS**, sin prefijo de ruta; `GPS_GATEWAY_ROUTES_PATH` con la ruta absoluta completa de consulta terminada en `/{route_id}`, y `GPS_GATEWAY_EVENTS_PATH` con la ruta absoluta completa del receptor de eventos. Los valores concretos los acuerda Gateway. Las rutas se validan y no se concatenan con prefijos de servicio. `GPS_PATHS_BASE_URL` y `GPS_OPERATIONS_EVENT_URL` son obsoletas: un valor no vacío causa error de configuración, sin fallback directo. Si el Gateway requiere credencial de servicio para consultas geográficas, proporcione `GPS_GATEWAY_ROUTES_TOKEN` de forma segura. El despacho utiliza `GPS_OPERATIONS_TOKEN` como credencial Bearer hacia Gateway y conserva el acuse durable de Operaciones. El cliente geográfico se invoca al aprovisionar, no en liveness/readiness ni por posición.

Conecte GPS y Gateway mediante una red overlay privada acordada y enrutable; cree previamente la red externa, ya que el archivo no la crea. Defina `GPS_GATEWAY_NETWORK` con su nombre acordado, valide con `docker stack config -c compose.swarm.yaml -c compose.gateway.yaml` y despliegue con `docker stack deploy -c compose.swarm.yaml -c compose.gateway.yaml acb-gps-lo`. El archivo adicional conecta las instancias GPS y su balanceador; Redis permanece en `gps-net`. No conecte GPS directamente a las redes privadas de Python u Operaciones para eludir Gateway. Presentación y el controlador administrativo entran por Gateway; éste debe preservar Bearer, `Idempotency-Key`, códigos HTTP y `Cache-Control: no-store`. Restringir el acceso directo al puerto publicado de GPS mediante firewall o retirar su publicación es obligatorio para el modelo Gateway confiable; Docker Swarm publica el puerto de host en las interfaces del nodo, no sólo en loopback. GPS verifica `GPS_GATEWAY_INTERNAL_TOKEN`, independiente del Bearer de observación, pero confía en la autorización contextual realizada por Gateway. No confía en cabeceras de identidad de cliente. Mantenga `GPS_OPERATIONS_DELIVERY_ENABLED=false` hasta acordar ruta, receptor, acuse durable y autenticación.

Para habilitar el control en un entorno de integración: inyecte fuera de Git dos secretos **distintos**, aleatorios de 32 a 64 bytes codificados base64url sin padding (`GPS_GATEWAY_INTERNAL_TOKEN` y `GPS_CONTROL_CREDENTIAL_KEY`); configure `GPS_GATEWAY_BASE_URL`, `GPS_GATEWAY_ROUTES_PATH`, `GPS_POLICIES_FILE=/etc/acb-gps/tracking-policies.yaml`, `GPS_CONTROL_ISSUANCE_WINDOW` y `GPS_CONTROL_REQUEST_TIMEOUT`; establezca `GPS_CONTROL_API_ENABLED=true`. `GPS_READ_API_ENABLED=true` registra también última posición e historial y exige control habilitado. Falta acordar los valores operativos del YAML y la ruta geográfica apta; no use los ejemplos sintéticos en recorridos reales. Los secretos pasados por variables de Compose son visibles para quien pueda inspeccionar el contenedor: proteger el acceso a Docker y preferir un mecanismo externo de secretos en despliegues posteriores. Véase [contrato Gateway](contrato-gateway-gps.md).

El healthcheck de Go ejecuta el propio binario (`/acb-gps healthcheck`) y el de Redis local usa `redis-cli ping`. Un fallo transitorio de Python u Operaciones no mata Go; Redis indisponible produce readiness 503 y liveness 200. Durante SIGTERM el servidor deja de aceptar conexiones y espera hasta `GPS_SHUTDOWN_TIMEOUT`; las reclamaciones de eventos no confirmadas quedan recuperables. La ejecución local se detiene sin borrar datos con `docker compose -f compose.yaml down` (sin `-v`). Revise estado con `docker compose -f compose.yaml ps` y logs con `docker compose -f compose.yaml logs acb_gps_lo acb_gps_redis`. En Swarm, use `docker stack services acb-gps-lo` y `docker service logs acb-gps-lo_acb_gps_lo`. No reinicie ni reemplace los servicios Python/MongoDB existentes para verificar GPS.

Para integración real aún faltan autorización contextual en Gateway, ruta Python `OperationalReady`, controlador administrativo, política aprobada y receptor de Operaciones. La [matriz](matriz-habilitacion.md) detalla pasos y verificaciones. El Dockerfile construye con Go 1.27.3 en etapa separada y ejecuta sólo el binario estático como usuario no privilegiado en Distroless; compilador y dependencias de build no llegan a la imagen final.
