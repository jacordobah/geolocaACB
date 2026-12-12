#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf 'MongoDB replica-set bootstrap: %s\n' "$*" >&2
  exit 1
}

replica_set="geoloca-rs"
members=("mongo-0:27017" "mongo-1:27017" "mongo-2:27017")

mongo_eval() {
  local host="$1"
  local script="$2"
  mongosh --quiet --tls --tlsCAFile /run/acb-tls/ca.crt \
    --host "$host" --eval "$script"
}

is_reachable() {
  mongo_eval "$1" 'db.adminCommand({ping: 1}).ok' >/dev/null 2>&1
}

reachable_members=()
deadline=$((SECONDS + 180))
while (( SECONDS < deadline )); do
  reachable_members=()
  for member in "${members[@]}"; do
    if is_reachable "$member"; then
      reachable_members+=("$member")
    fi
  done
  (( ${#reachable_members[@]} >= 2 )) && break
  sleep 5
done

if (( ${#reachable_members[@]} < 2 )); then
  fail "only ${#reachable_members[@]} member(s) are reachable; two voters are required for quorum."
fi

configured_member=""
for member in "${reachable_members[@]}"; do
  set_id="$(mongo_eval "$member" 'try { print(rs.conf()._id); } catch (e) { print("UNINITIALIZED"); }' 2>/dev/null || true)"
  if [[ "$set_id" == "UNINITIALIZED" ]]; then
    continue
  fi
  [[ "$set_id" == "$replica_set" ]] || fail "$member belongs to unexpected replica set '$set_id'."
  configured_member="$member"
  break
done

if [[ -z "$configured_member" ]]; then
  deadline=$((SECONDS + 180))
  while (( ${#reachable_members[@]} < 3 && SECONDS < deadline )); do
    reachable_members=()
    for member in "${members[@]}"; do
      if is_reachable "$member"; then
        reachable_members+=("$member")
      fi
    done
    (( ${#reachable_members[@]} == 3 )) && break
    sleep 5
  done
  (( ${#reachable_members[@]} == 3 )) || fail 'no replica-set configuration exists and all three members are not reachable; refusing a partial bootstrap.'
  mongo_eval "mongo-0:27017" '
    const hosts = ["mongo-0:27017", "mongo-1:27017", "mongo-2:27017"];
    const result = rs.initiate({
      _id: "geoloca-rs",
      members: hosts.map((host, id) => ({_id: id, host}))
    });
    if (result.ok !== 1) throw new Error(JSON.stringify(result));
  ' || fail 'rs.initiate failed; inspect member logs and retry after correcting the cause.'
  configured_member="mongo-0:27017"
fi

primary=""
deadline=$((SECONDS + 180))
while (( SECONDS < deadline )); do
  for member in "${reachable_members[@]}"; do
    role="$(mongo_eval "$member" 'print(db.hello().isWritablePrimary ? "PRIMARY" : "SECONDARY")' 2>/dev/null || true)"
    if [[ "$role" == "PRIMARY" ]]; then
      primary="$member"
      break
    fi
  done
  [[ -n "$primary" ]] && break
  sleep 5
done
[[ -n "$primary" ]] || fail 'no primary elected within 180 seconds; no forced reconfiguration was attempted.'

reachable_members=()
for member in "${members[@]}"; do
  if is_reachable "$member"; then
    reachable_members+=("$member")
  fi
done
(( ${#reachable_members[@]} >= 2 )) || fail 'quorum was lost before member reconciliation; no replica-set changes were made.'

reachable_csv="$(IFS=,; printf '%s' "${reachable_members[*]}")"
mongo_eval "$primary" "
  const expected = [\"mongo-0:27017\", \"mongo-1:27017\", \"mongo-2:27017\"];
  const reachable = \"${reachable_csv}\".split(\",\");
  const config = rs.conf();
  if (config._id !== \"${replica_set}\") throw new Error(\"Unexpected replica-set identity: \" + config._id);
  const current = config.members.map(member => member.host);
  const unexpected = current.filter(host => !expected.includes(host));
  if (unexpected.length) throw new Error(\"Unexpected configured member(s): \" + unexpected.join(\", \"));
  for (const host of expected) {
    if (!current.includes(host) && reachable.includes(host)) {
      const result = rs.add(host);
      if (result.ok !== 1) throw new Error(JSON.stringify(result));
      print(\"Added missing member \" + host);
    }
  }
" || fail 'member reconciliation failed; no existing member was removed or force-reconfigured.'

all_healthy=false
deadline=$((SECONDS + 180))
while (( SECONDS < deadline )); do
  if mongo_eval "$primary" '
    const expected = ["mongo-0:27017", "mongo-1:27017", "mongo-2:27017"];
    const status = rs.status();
    const known = status.members.map(member => member.name);
    const unavailable = expected.filter(host => !known.includes(host) ||
      status.members.some(member => member.name === host && member.health !== 1));
    if (unavailable.length) throw new Error(unavailable.join(", "));
  ' >/dev/null 2>&1; then
    all_healthy=true
    break
  fi
  sleep 5
done
[[ "$all_healthy" == "true" ]] || fail 'not all three configured members are healthy; restore the member volume or follow the documented empty-volume recovery. No forced reconfiguration was attempted.'

printf 'MongoDB replica set %s has an elected primary; reachable members: %s\n' "$replica_set" "$reachable_csv"
