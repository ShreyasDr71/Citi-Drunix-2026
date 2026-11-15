.PHONY: test vet up down reset smoke verify logs

test:
	cd chaincode && go test -race ./...
	cd app && go test -race ./...

vet:
	cd chaincode && go vet ./...
	cd app && go vet ./...

# Start the 4-org Drunix network, the chaincode and the app on
# http://127.0.0.1:8480 (first run builds the tools, chaincode and app images).
up:
	docker compose up -d --build

# Stop, keeping ledger and identities.
down:
	docker compose down

# Stop and wipe ledger, state and identities.
reset:
	docker compose down -v

# Prove the network: 3-of-4 commits, policy rejection, private data, JSON guard.
smoke:
	docker compose run --rm --no-deps -v ./network/smoke.sh:/smoke.sh:ro --entrypoint bash network-setup /smoke.sh

# End to end on the running network: scenarios A-D, parity checks, contested
# cross-org pairs, and one orderer stopped (see verify.py).
verify:
	python3 verify.py

logs:
	docker compose logs -f app jaal-cc
