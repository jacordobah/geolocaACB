#!/bin/sh
set -eu

if [ ! -s /data/sentinel.conf ]; then
    cp /etc/redis/sentinel.conf /data/sentinel.conf
fi
chown redis:redis /data/sentinel.conf

exec /usr/local/bin/docker-entrypoint.sh redis-server /data/sentinel.conf --sentinel
