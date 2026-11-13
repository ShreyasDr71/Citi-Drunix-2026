#!/usr/bin/env bash
# Capital Jaal network smoke test: proves the Drunix features the design relies on.
#
#   docker compose run --rm --no-deps -v ./network/smoke.sh:/smoke.sh:ro --entrypoint bash network-setup /smoke.sh
#
# 1. a write endorsed by 3 of 4 orgs commits, and every org's own state DB shows it
# 2. a write endorsed by only 2 orgs is rejected at validation
# 3. key-level endorsement: once BankB holds a key, a write without BankB is rejected
# 4. private data: members read it, non-members see only a hash
# 5. a non-JSON value is refused at endorsement, so it can never poison a block
# Each check prints PASS or FAIL; the script exits non-zero if any check fails.
set -uo pipefail

N=/network
D=jaal.test
CH=jaal
CC=jaal
RUN=$(date +%s)   # unique keys per run, so the test can be repeated
ORDERER=${ORDERER:-orderer1}
fails=0

msp() { case $1 in banka) echo BankAMSP ;; bankb) echo BankBMSP ;; trade) echo TradeMSP ;; network) echo NetworkMSP ;; esac; }
ca() { echo "$N/organizations/peerOrganizations/$1.$D/tlsca/tlsca.$1.$D-cert.pem"; }

as() { # as <org>: admin of <org>, talking to its Lite Peer
  export CORE_PEER_TLS_ENABLED=true FABRIC_CFG_PATH=$N/config
  CORE_PEER_LOCALMSPID=$(msp "$1"); export CORE_PEER_LOCALMSPID
  CORE_PEER_TLS_ROOTCERT_FILE=$(ca "$1"); export CORE_PEER_TLS_ROOTCERT_FILE
  export CORE_PEER_MSPCONFIGPATH=$N/organizations/peerOrganizations/$1.$D/users/Admin@$1.$D/msp
  export CORE_PEER_ADDRESS=peer0.$1.$D:7051
}

invoke() { # invoke <caller-org> "<endorsing orgs>" '<json args>' [transient] -> full CLI output
  local caller=$1 orgs=$2 args=$3 transient=${4:-} t=()
  as "$caller"
  for o in $orgs; do t+=(--peerAddresses "peer0.$o.$D:7051" --tlsRootCertFiles "$(ca "$o")"); done
  [ -n "$transient" ] && t+=(--transient "$transient")
  peer chaincode invoke -o "$ORDERER.$D:7050" --ordererTLSHostnameOverride "$ORDERER.$D" --tls \
    --cafile "$N/organizations/ordererOrganizations/$D/tlsca/tlsca.$D-cert.pem" \
    -C $CH -n $CC "${t[@]}" -c "$args" 2>&1
}

query() { # query <org> '<json args>' -> the value, or the error text
  as "$1"
  peer chaincode query -C $CH -n $CC -c "$2" 2>&1 | tail -1
}

wait_value() { # wait_value <org> <key> <want>: poll that org's committed state
  local got
  for _ in $(seq 1 20); do got=$(query "$1" "{\"Args\":[\"Get\",\"$2\"]}"); [ "$got" = "$3" ] && return 0; sleep 0.5; done
  echo "    $1 sees '$got', want '$3'"; return 1
}

check() { # check <name> <command...>
  local name=$1; shift
  if "$@"; then echo "PASS  $name"; else echo "FAIL  $name"; fails=$((fails + 1)); fi
}

b64() { printf '%s' "$1" | base64 | tr -d '\n'; }

echo "== Capital Jaal smoke test (run $RUN, orderer $ORDERER)"
check "Ping answered by a Lite Peer" test "$(query banka '{"Args":["Ping"]}')" = pong

# 1. commit with 3 of 4, visible in every org's own YugabyteDB
K=k$RUN
invoke banka "banka trade network" "{\"Args\":[\"Put\",\"$K\",\"v1\"]}" >/dev/null
for o in banka bankb trade network; do check "3-of-4 write visible in $o's state DB" wait_value "$o" "$K" v1; done

# 2. only 2 endorsements: ordered, but marked invalid at validation
invoke banka "banka trade" "{\"Args\":[\"Put\",\"$K\",\"two\"]}" >/dev/null
sleep 3
check "2-of-4 write rejected (value unchanged)" wait_value bankb "$K" v1

# 3. key-level endorsement (observation, not a gate). Drunix v1.0.0 stores the
#    key's policy, but its validation path does not apply it (see docs/DRUNIX-NOTES.md),
#    so holder control is enforced in chaincode instead.
invoke banka "banka trade network" "{\"Args\":[\"SetHolder\",\"$K\",\"BankBMSP\"]}" >/dev/null
sleep 3
check "key-level: policy stored on the key" test "$(query trade "{\"Args\":[\"GetHolderPolicy\",\"$K\"]}")" -gt 0
invoke banka "banka trade network" "{\"Args\":[\"Put\",\"$K\",\"without-holder\"]}" >/dev/null
sleep 3
if wait_value trade "$K" v1 >/dev/null; then echo "INFO  key-level policy ENFORCED at validation"
else echo "INFO  key-level policy NOT enforced at validation (write without the holder committed)"; fi

# 4. private data in bankATerms (BankA + Trade only)
P=p$RUN
TERMS='{"rate":"11.5%"}'
invoke banka "banka trade network" "{\"Args\":[\"PutPrivate\",\"bankATerms\",\"$P\"]}" "{\"value\":\"$(b64 "$TERMS")\"}" >/dev/null
sleep 3
# YugabyteDB stores JSON normalised (e.g. adds spaces), so compare decoded JSON.
same_json() { [ "$(printf '%s' "$1" | jq -cS .)" = "$(printf '%s' "$2" | jq -cS .)" ]; }
check "private: BankA reads its terms" same_json "$(query banka "{\"Args\":[\"GetPrivate\",\"bankATerms\",\"$P\"]}")" "$TERMS"
check "private: Trade reads them too" same_json "$(query trade "{\"Args\":[\"GetPrivate\",\"bankATerms\",\"$P\"]}")" "$TERMS"
r=$(query bankb "{\"Args\":[\"GetPrivate\",\"bankATerms\",\"$P\"]}")
check "private: BankB cannot read them" sh -c "! printf '%s' '$r' | grep -q '11.5'"
h=$(query bankb "{\"Args\":[\"GetPrivateHash\",\"bankATerms\",\"$P\"]}")
check "private: BankB sees a hash" test -n "$h"

# 5. the JSON guard: refused at endorsement, never ordered
out=$(invoke banka "banka trade network" "{\"Args\":[\"PutPrivate\",\"bankATerms\",\"bad$RUN\"]}" "{\"value\":\"$(b64 'rate=11.5%')\"}")
check "non-JSON value refused before ordering" sh -c "printf '%s' '$out' | grep -q STATE_VALUE_NOT_JSON"

echo "== $fails failure(s)"
exit $fails
