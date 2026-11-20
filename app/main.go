// Command app is the Capital Jaal API and UI: one process holding one
// gateway connection per organisation (D11).
//
// Configuration (environment):
//
//	ADDR          listen address (default :8080)
//	NETWORK_DIR   the network volume with client identities (default /network)
//	DATA_DIR      off-ledger store (default /data)
//	CHANNEL       channel name (default jaal)
//	CHAINCODE     chaincode name (default jaal)
//	DOMAIN        organisation domain (default jaal.test)
//	WRITES_PER_MINUTE  write limit per public client address (default 0: none)
//	OPENROUTER_API_KEY turns on AI explanations (refusals, summaries); unset: off
//	AI_MODEL           OpenRouter models for them, comma-separated, first preferred
//	                   (default: free models, see explain.DefaultModels)
//	AI_CALLS_PER_HOUR  explanations per public client address per hour (default 20)
//	AI_CALLS_PER_DAY   explanations per day across all callers (default 300)
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"capitaljaal/app/internal/api"
	"capitaljaal/app/internal/cast"
	"capitaljaal/app/internal/explain"
	"capitaljaal/app/internal/fabric"
	"capitaljaal/app/internal/offledger"
	"capitaljaal/app/internal/state"
)

//go:embed web
var webFiles embed.FS

// UI is the embedded single-page UI.
func UI() fs.FS {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	return sub
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// orgHost is an MSP's host label: BankAMSP -> banka.
func orgHost(msp string) string { return strings.ToLower(strings.TrimSuffix(msp, "MSP")) }

func main() {
	addr := env("ADDR", ":8080")
	netDir := env("NETWORK_DIR", "/network")
	dataDir := env("DATA_DIR", "/data")
	channel, chaincode, domain := env("CHANNEL", "jaal"), env("CHAINCODE", "jaal"), env("DOMAIN", "jaal.test")

	var orgs []fabric.Org
	dsns := map[string]string{}
	peers := map[string][]string{}
	for _, msp := range cast.Orgs {
		h := orgHost(msp)
		lite := fmt.Sprintf("peer0.%s.%s", h, domain)
		orgs = append(orgs, fabric.Org{MSP: msp, Endpoint: lite + ":7051", Hostname: lite})
		dsns[msp] = env("DSN_"+strings.ToUpper(h), fmt.Sprintf("postgres://yugabyte:yugabyte@yugabyte-%s:5433/yugabyte?sslmode=disable", h))
		peers[msp] = []string{lite + ":7051", fmt.Sprintf("peer1.%s.%s:7061", h, domain)}
	}
	orderers := []string{}
	for i := 1; i <= 3; i++ {
		orderers = append(orderers, fmt.Sprintf("orderer%d.%s:7050", i, domain))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := state.Open(ctx, channel, chaincode, dsns)
	if err != nil {
		log.Fatalf("state databases: %v", err)
	}
	defer db.Close()
	fab, err := fabric.Connect(netDir, channel, chaincode, orgs, db)
	if err != nil {
		log.Fatalf("gateways: %v", err)
	}
	defer fab.Close()
	// Private terms go only to the holder bank's collection (shared with
	// Trade). Endorsers: the caller's org, Trade and Network: 3 of 4, and
	// never the competing bank.
	fab.TransientEndorsers = func(caller string) []string {
		out := []string{caller}
		for _, o := range []string{"TradeMSP", "NetworkMSP"} {
			if o != caller {
				out = append(out, o)
			}
		}
		return out
	}
	off, err := offledger.Open(dataDir)
	if err != nil {
		log.Fatalf("off-ledger store: %v", err)
	}

	writesPerMinute, err := strconv.Atoi(env("WRITES_PER_MINUTE", "0"))
	if err != nil || writesPerMinute < 0 {
		log.Fatalf("WRITES_PER_MINUTE must be a non-negative whole number")
	}

	var ai *explain.Service
	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		perHour, err1 := strconv.Atoi(env("AI_CALLS_PER_HOUR", "20"))
		perDay, err2 := strconv.Atoi(env("AI_CALLS_PER_DAY", "300"))
		if err1 != nil || err2 != nil || perHour < 0 || perDay < 0 {
			log.Fatalf("AI_CALLS_PER_HOUR and AI_CALLS_PER_DAY must be non-negative whole numbers")
		}
		ai = explain.New(explain.NewOpenRouter(key, os.Getenv("AI_MODEL")), explain.Limits{PerHour: perHour, PerDay: perDay})
		log.Printf("AI explanations on (model %s, %d per address per hour, %d per day)", ai.Model(), perHour, perDay)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           api.New(api.Config{Orderers: orderers, Peers: peers, WritesPerMinute: writesPerMinute, AI: ai}, fab, db, off, UI()).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("capital jaal listening on %s (channel %s, chaincode %s)", addr, channel, chaincode)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
