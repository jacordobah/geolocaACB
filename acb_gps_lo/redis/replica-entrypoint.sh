#!/bin/sh
set -eu

set -- \
    --appendonly yes \
    --appendfsync "${REDIS_AOF_FSYNC:-always}" \
    --maxmemory "${REDIS_MAXMEMORY:-512mb}" \
    --maxmemory-policy noeviction

if [ "${GPS_REDIS_ROLE:-replica}" = "replica" ]; then
    primary_address=${GPS_REDIS_PRIMARY_ADDR:-acb_gps_redis:6379}
    case "$primary_address" in
        *:*) ;;
        *)
            echo "GPS_REDIS_PRIMARY_ADDR must be host:port" >&2
            exit 1
            ;;
    esac
    primary_host=${primary_address%:*}
    primary_port=${primary_address##*:}
    case "$primary_host" in
        ""|*[!A-Za-z0-9._-]*)
            echo "GPS_REDIS_PRIMARY_ADDR has an invalid host" >&2
            exit 1
            ;;
    esac
    case "$primary_port" in
        ""|*[!0-9]*)
            echo "GPS_REDIS_PRIMARY_ADDR has an invalid port" >&2
            exit 1
            ;;
    esac
    set -- "$@" --replicaof "$primary_host" "$primary_port"
elif [ "${GPS_REDIS_ROLE:-replica}" != "primary" ]; then
    echo "GPS_REDIS_ROLE must be primary or replica" >&2
    exit 1
fi

exec redis-server "$@"
