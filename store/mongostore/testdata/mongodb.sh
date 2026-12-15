#!/bin/sh
# The MongoDB adapter's tests against a real replica set: one mongod in a container, on loopback only, made a one-node replica set, then the mongodb build's tests.
set -eu
cd "$(dirname "$0")/../../.."
image=${NW_MANKIT_TEST_MONGODB_IMAGE:-mongo:8.0}
name=mankit-mongodb-$$
docker run -d --rm --name "$name" -p 127.0.0.1::27017 "$image" --replSet rs0 --bind_ip_all >/dev/null
trap 'docker stop "$name" >/dev/null' EXIT
port=$(docker port "$name" 27017/tcp | head -n1 | sed 's/.*://')
# The server takes a moment to listen; rs.initiate answers ok once the set is made.
tries=0
until docker exec "$name" mongosh --quiet --eval 'rs.initiate().ok' >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] || { echo "the replica set did not start"; exit 1; }
	sleep 1
done
# The member is named as the container sees itself, so the tests connect straight to it rather than by the set's own list.
NW_MANKIT_TEST_MONGODB_URL="mongodb://127.0.0.1:$port/mankittest?directConnection=true" go test -count=1 -tags mongodb ./store/mongostore
