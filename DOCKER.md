# Ejecucion con Docker

> Para el stack completo (admin, gateway, web y app de guias), usa
> `Start-ACB.ps1` en Windows o `Start-ACB.sh` en Linux/macOS desde la raiz del
> workspace. Este documento describe el arranque aislado de `geolocaACB`.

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
- MongoDB: `localhost:27017` para el miembro inicial; los tres miembros usan
  los volumenes separados `mongo_data`, `mongo_replica_1_data` y
  `mongo_replica_2_data`.

GPS mantiene su Redis primario y dos replicas en la red privada `gps-net`; no
publican esos puertos al host. Sus datos se conservan en volumenes separados.
El contenedor GPS tambien se conecta a la red externa `acb-net`; el balanceador publica el alias
`geoloca-gps` para que el API Gateway alcance el grupo sin acceder directamente
a una instancia.

El Compose local monta `ACB_TLS_DIR/ca.crt` en GPS para validar su endpoint
HTTPS de readiness y las llamadas salientes HTTPS al API Gateway.

Esta ejecucion de `docker compose up` es para desarrollo local e inicializa un
Replica Set MongoDB de tres miembros y tres instancias Redis con replicacion
nativa. Redis no tiene failover automatico. Los procedimientos y limites de
promocion estan en [../DATABASE_REPLICATION.md](../DATABASE_REPLICATION.md).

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

## Persistencia y disponibilidad de datos

MongoDB usa eleccion de primary nativa del Replica Set, mientras que la
promocion Redis es manual. Los volumenes son locales a cada miembro y no son
backups; realiza respaldos independientes. El escalado de procesos GPS no
anade nodos de base de datos ni cambia sus roles.
