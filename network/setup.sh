#!/usr/bin/env bash
# Capital Jaal: Drunix bootstrap, run by one-shot containers in docker compose.
#
# Mirrors the upstream Drunix test-network scripts (network.sh, createChannel.sh,
# setAnchorPeer.sh, deployCCAAS.sh), but for 4 organisations and 3 Raft orderers,
# addressing nodes by service name. Every step checks before acting, so it is
# safe to rerun on every `docker compose up`.
#
#   setup.sh crypto    identities, channel genesis block, ccaas builder, client identities
#   setup.sh network   orderers join, peers join, anchor peers, chaincode definition (CCAAS)
set -euo pipefail

N=/network
DOMAIN=jaal.test
ORGS=(banka bankb trade network)
ORDERERS=(orderer1 orderer2 orderer3)
CHANNEL=${CHANNEL:-jaal}
CC_NAME=${CC_NAME:-jaal}
CC_VERSION=${CC_VERSION:-1.0}
CC_SEQUENCE=${CC_SEQUENCE:-1}
CC_ADDRESS=${CC_ADDRESS:-jaal-cc:9999}
# Any 3 of the 4 organisations: no single party, and no two parties, can write alone.
CC_POLICY="OutOf(3,'BankAMSP.peer','BankBMSP.peer','TradeMSP.peer','NetworkMSP.peer')"

log() { echo "[setup $(date -u +%H:%M:%S)] $*"; }
msp() { case $1 in banka) echo BankAMSP ;; bankb) echo BankBMSP ;; trade) echo TradeMSP ;; network) echo NetworkMSP ;; esac; }
orgdir() { echo "$N/organizations/peerOrganizations/$1.$DOMAIN"; }

crypto() {
  if [ -f "$N/.crypto-done" ]; then log "crypto material already present"; return; fi
  cp -r /opt/network-template/. "$N/"
  cd "$N"
  cryptogen generate --config=crypto-config.yaml --output=organizations
  mkdir -p channel-artifacts cc
  FABRIC_CFG_PATH="$N/configtx" configtxgen -profile JaalChannel -outputBlock "channel-artifacts/$CHANNEL.block" -channelID "$CHANNEL"

  # Client identities for the Capital Jaal API: every user and the admin of each org.
  for o in "${ORGS[@]}"; do
    local d m; d=$(orgdir "$o"); m=$(msp "$o")
    for u in "$d"/users/*; do
      local name; name=$(basename "$u")
      mkdir -p "clients/$m/$name"
      cp "$u"/msp/signcerts/*.pem "clients/$m/$name/cert.pem"
      cp "$u"/msp/keystore/* "clients/$m/$name/key.pem"
    done
    cp "$d/peers/peer0.$o.$DOMAIN/tls/ca.crt" "clients/$m/tls-ca.crt"
  done
  chmod -R a+rX "$N"   # chaincode and API containers run as non-root
  touch .crypto-done
  log "crypto material generated for ${#ORGS[@]} orgs and ${#ORDERERS[@]} orderers"
}

# ---- peer CLI context (mirrors upstream envVar.sh setGlobals) ----
ORDERER_CA=$N/organizations/ordererOrganizations/$DOMAIN/tlsca/tlsca.$DOMAIN-cert.pem
ORDERER=orderer1.$DOMAIN:7050
OTLS=(-o "$ORDERER" --ordererTLSHostnameOverride "orderer1.$DOMAIN" --tls --cafile "$ORDERER_CA")

as() { # as <org> <lite|committing>
  local org=$1 port idx
  case $2 in lite) idx=0 port=7051 ;; committing) idx=1 port=7061 ;; esac
  export CORE_PEER_TLS_ENABLED=true FABRIC_CFG_PATH=$N/config
  CORE_PEER_LOCALMSPID=$(msp "$org"); export CORE_PEER_LOCALMSPID
  export CORE_PEER_TLS_ROOTCERT_FILE=$(orgdir "$org")/tlsca/tlsca.$org.$DOMAIN-cert.pem
  export CORE_PEER_MSPCONFIGPATH=$(orgdir "$org")/users/Admin@$org.$DOMAIN/msp
  export CORE_PEER_ADDRESS=peer$idx.$org.$DOMAIN:$port
}

wait_port() { # wait_port host port
  for _ in $(seq 1 150); do nc -z "$1" "$2" 2>/dev/null && return 0; sleep 2; done
  log "timeout waiting for $1:$2"; return 1
}

retry() { for i in $(seq 1 20); do "$@" && return 0; log "retry $i: $*"; sleep 4; done; return 1; }

join_orderer() { # join_orderer <orderer>
  local od=$N/organizations/ordererOrganizations/$DOMAIN/orderers/$1.$DOMAIN/tls
  local args=(-o "$1.$DOMAIN:7053" --ca-file "$ORDERER_CA" --client-cert "$od/server.crt" --client-key "$od/server.key")
  if osnadmin channel list "${args[@]}" 2>/dev/null | grep -q "\"$CHANNEL\""; then log "$1 already in $CHANNEL"; return; fi
  retry osnadmin channel join --channelID "$CHANNEL" --config-block "$N/channel-artifacts/$CHANNEL.block" "${args[@]}"
}

join_peer() { # join_peer <org> <lite|committing>
  as "$1" "$2"
  if peer channel list 2>/dev/null | grep -qx "$CHANNEL"; then log "$CORE_PEER_ADDRESS already joined"; return; fi
  retry peer channel join -b "$N/channel-artifacts/$CHANNEL.block"
}

set_anchor() { # anchor = the org's Committing Peer, as in upstream setAnchorPeer.sh
  local org=$1 m; m=$(msp "$1")
  as "$org" committing
  local w=$N/channel-artifacts/anchor-$org && mkdir -p "$w"
  retry peer channel fetch config "$w/config_block.pb" "${OTLS[@]}" -c "$CHANNEL"
  configtxlator proto_decode --input "$w/config_block.pb" --type common.Block --output "$w/config_block.json"
  jq .data.data[0].payload.data.config "$w/config_block.json" > "$w/config.json"
  if jq -e ".channel_group.groups.Application.groups.$m.values.AnchorPeers" "$w/config.json" >/dev/null; then log "anchor peer for $m already set"; return; fi
  jq ".channel_group.groups.Application.groups.$m.values += {\"AnchorPeers\":{\"mod_policy\":\"Admins\",\"value\":{\"anchor_peers\":[{\"host\":\"peer1.$org.$DOMAIN\",\"port\":7061}]},\"version\":\"0\"}}" "$w/config.json" > "$w/modified.json"
  configtxlator proto_encode --input "$w/config.json" --type common.Config --output "$w/original.pb"
  configtxlator proto_encode --input "$w/modified.json" --type common.Config --output "$w/modified.pb"
  configtxlator compute_update --channel_id "$CHANNEL" --original "$w/original.pb" --updated "$w/modified.pb" --output "$w/update.pb"
  configtxlator proto_decode --input "$w/update.pb" --type common.ConfigUpdate --output "$w/update.json"
  echo "{\"payload\":{\"header\":{\"channel_header\":{\"channel_id\":\"$CHANNEL\",\"type\":2}},\"data\":{\"config_update\":$(cat "$w/update.json")}}}" | jq . > "$w/envelope.json"
  configtxlator proto_encode --input "$w/envelope.json" --type common.Envelope --output "$w/anchors.tx"
  retry peer channel update "${OTLS[@]}" -c "$CHANNEL" -f "$w/anchors.tx"
}

deploy_chaincode() {
  local p=$N/cc/pkg && rm -rf "$p" && mkdir -p "$p"
  cd "$p"
  echo "{\"address\":\"$CC_ADDRESS\",\"dial_timeout\":\"10s\",\"tls_required\":false}" > connection.json
  echo "{\"type\":\"ccaas\",\"label\":\"${CC_NAME}_${CC_VERSION}\"}" > metadata.json
  # deterministic archives -> the package ID is stable across restarts
  tar --sort=name --mtime='2026-01-01' --owner=0 --group=0 --numeric-owner -cf - connection.json | gzip -n > code.tar.gz
  tar --sort=name --mtime='2026-01-01' --owner=0 --group=0 --numeric-owner -cf - metadata.json code.tar.gz | gzip -n > "$N/cc/$CC_NAME.tar.gz"
  cd "$N"
  as banka lite
  local id; id=$(peer lifecycle chaincode calculatepackageid "$N/cc/$CC_NAME.tar.gz")
  echo -n "$id" > "$N/cc/package_id.tmp" && mv "$N/cc/package_id.tmp" "$N/cc/package_id" && chmod a+r "$N/cc/package_id"
  log "package id $id"

  # Chaincode runs on the Lite Peers (endorsement), so it is installed there.
  for o in "${ORGS[@]}"; do
    as "$o" lite
    if peer lifecycle chaincode queryinstalled 2>/dev/null | grep -q "$id"; then log "installed on $o Lite Peer"; else retry peer lifecycle chaincode install "$N/cc/$CC_NAME.tar.gz"; fi
  done

  as banka committing
  if peer lifecycle chaincode querycommitted -C "$CHANNEL" -n "$CC_NAME" 2>/dev/null | grep -q "Sequence: $CC_SEQUENCE,"; then
    log "chaincode definition already committed"; return
  fi
  local def=("${OTLS[@]}" --channelID "$CHANNEL" --name "$CC_NAME" --version "$CC_VERSION" --sequence "$CC_SEQUENCE"
    --signature-policy "$CC_POLICY" --collections-config "$N/collections_config.json")
  for o in "${ORGS[@]}"; do as "$o" committing; retry peer lifecycle chaincode approveformyorg "${def[@]}" --package-id "$id"; done
  local targets=()
  for o in "${ORGS[@]}"; do targets+=(--peerAddresses "peer1.$o.$DOMAIN:7061" --tlsRootCertFiles "$(orgdir "$o")/tlsca/tlsca.$o.$DOMAIN-cert.pem"); done
  as banka committing
  retry peer lifecycle chaincode commit "${def[@]}" "${targets[@]}"
  retry sh -c "peer lifecycle chaincode querycommitted -C $CHANNEL -n $CC_NAME | grep -q 'Sequence: $CC_SEQUENCE,'"
  log "chaincode $CC_NAME committed: policy $CC_POLICY, collections bankATerms and bankBTerms"
}

network() {
  cd "$N"
  for o in "${ORDERERS[@]}"; do wait_port "$o.$DOMAIN" 7053; done
  for o in "${ORGS[@]}"; do wait_port "peer0.$o.$DOMAIN" 7051; wait_port "peer1.$o.$DOMAIN" 7061; done
  for o in "${ORDERERS[@]}"; do join_orderer "$o"; done
  for o in "${ORGS[@]}"; do join_peer "$o" committing; join_peer "$o" lite; done
  for o in "${ORGS[@]}"; do set_anchor "$o"; done
  deploy_chaincode
  log "Drunix network ready: channel $CHANNEL, chaincode $CC_NAME, ${#ORGS[@]} orgs, ${#ORDERERS[@]} orderers"
}

case "${1:-}" in
  crypto) crypto ;;
  network) network ;;
  *) echo "usage: setup.sh crypto|network"; exit 2 ;;
esac
