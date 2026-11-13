// Command jaal-cc runs the Capital Jaal chaincode as an external chaincode
// service (chaincode-as-a-service). The Drunix Lite Peers connect to it; it
// never connects out.
//
// Sprint 0: only the functions needed to prove the network works. The business
// rules (package rules) are wired in from Sprint 1.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"capitaljaal/chaincode/ledger"
	"capitaljaal/chaincode/policy"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
)

// Orgs is every organisation on the channel, in a fixed order.
var Orgs = []string{"BankAMSP", "BankBMSP", "TradeMSP", "NetworkMSP"}

type chaincode struct{}

// probe is the JSON shape of a Sprint 0 test value.
type probe struct {
	Value string `json:"value"`
}

func (chaincode) Init(shim.ChaincodeStubInterface) *peer.Response { return shim.Success(nil) }

func (chaincode) Invoke(stub shim.ChaincodeStubInterface) *peer.Response {
	fn, args := stub.GetFunctionAndParameters()
	switch {
	case fn == "Ping":
		return shim.Success([]byte("pong"))

	case fn == "Put" && len(args) == 2: // Put key value, stored as {"value": ...}
		if err := ledger.PutJSON(stub, args[0], probe{Value: args[1]}); err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success(nil)

	case fn == "Get" && len(args) == 1: // Get key (point read)
		v, err := stub.GetState(args[0])
		if err != nil {
			return shim.Error(err.Error())
		}
		if v == nil {
			return shim.Error("NOT_FOUND")
		}
		var p probe
		if err := json.Unmarshal(v, &p); err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success([]byte(p.Value))

	case fn == "SetHolder" && len(args) == 2: // SetHolder key holderMSP
		ep, err := policy.HolderPolicy(args[1], Orgs, 3)
		if err != nil {
			return shim.Error(err.Error())
		}
		if err := stub.SetStateValidationParameter(args[0], ep); err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success(nil)

	case fn == "GetHolderPolicy" && len(args) == 1: // GetHolderPolicy key -> size of stored key-level policy
		ep, err := stub.GetStateValidationParameter(args[0])
		if err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success([]byte(fmt.Sprintf("%d", len(ep))))

	case fn == "PutPrivate" && len(args) == 2: // PutPrivate collection key; JSON value in transient "value"
		t, err := stub.GetTransient()
		if err != nil {
			return shim.Error(err.Error())
		}
		if err := ledger.PutPrivateRaw(stub, args[0], args[1], t["value"]); err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success(nil)

	case fn == "GetPrivate" && len(args) == 2: // GetPrivate collection key
		v, err := stub.GetPrivateData(args[0], args[1])
		if err != nil {
			return shim.Error(err.Error())
		}
		if v == nil {
			return shim.Error("NOT_FOUND")
		}
		return shim.Success(v)

	case fn == "GetPrivateHash" && len(args) == 2: // GetPrivateHash collection key (any org)
		v, err := stub.GetPrivateDataHash(args[0], args[1])
		if err != nil {
			return shim.Error(err.Error())
		}
		return shim.Success(v)
	}
	return shim.Error("UNKNOWN_FUNCTION")
}

func main() {
	id, addr := os.Getenv("CHAINCODE_ID"), os.Getenv("CHAINCODE_SERVER_ADDRESS")
	if id == "" || addr == "" {
		log.Fatal("CHAINCODE_ID and CHAINCODE_SERVER_ADDRESS are required")
	}
	srv := &shim.ChaincodeServer{CCID: id, Address: addr, CC: chaincode{}, TLSProps: shim.TLSProperties{Disabled: true}}
	log.Printf("jaal chaincode %s listening on %s", id, addr)
	if err := srv.Start(); err != nil {
		log.Fatalf("chaincode server: %v", err)
	}
}
