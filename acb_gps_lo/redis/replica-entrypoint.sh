#!/bin/sh
set -eu

set -- \
    --appendonly yes \
    --appendfsync "${REDIS_AOF_FSYNC:-always}" \
    --maxmemory "${REDIS_MAXMEMORY:-512mb}" \
    --maxmemory-policy noeviction

if [ "${GPS_REDIS_ROLE:-replica}" = "replica" ]; then
    set -- "$@" --replicaof "${GPS_REDIS_PRIMARY_ADDR:-acb_gps_redis:6379}"
elif [ "${GPS_REDIS_ROLE:-replica}" != "primary" ]; then
    echo "GPS_REDIS_ROLE must be primary or replica" >&2
    exit 1
fi

exec redis-server "$@"
