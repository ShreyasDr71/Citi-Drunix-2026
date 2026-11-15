// Package fabric connects the Capital Jaal API to the Drunix network.
//
// Each organisation's Lite Peer hosts a Fabric Gateway. The API keeps one
// gRPC connection per organisation and one signing identity per simulated
// participant, so every participant submits through its own org's Lite Peer
// (D11). The gateway gathers endorsements to satisfy the 3-of-4 policy,
// orders the transaction and reports the Committing Peer's validation.
//
// Every write ends in exactly one of four outcomes (E14):
//
//	COMMITTED  valid, and visible in the caller's own org's state database
//	REJECTED   the chaincode refused it at endorsement; nothing was ordered
//	INVALID    ordered, then marked invalid at validation (MVCC, policy)
//	FAILED     the network did not answer (timeout, unreachable node)
package fabric

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"capitaljaal/chaincode/codes"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/hash"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// Outcomes.
const (
	Committed = "COMMITTED"
	Rejected  = "REJECTED"
	Invalid   = "INVALID"
	Failed    = "FAILED"
)

// Result is one transaction attempt, end to end.
type Result struct {
	Outcome string     `json:"outcome"`
	Code    codes.Code `json:"code,omitempty"`
	// Reason is the catalogue's plain-language reason for Code.
	Reason string `json:"reason,omitempty"`
	Detail string `json:"detail,omitempty"`
	Fn     string `json:"fn"`
	TxID   string `json:"txId,omitempty"`
	Block  uint64 `json:"block,omitempty"`
	// Timings in milliseconds: endorsement, ordering to validation, and
	// until the caller's own state database showed the transaction.
	EndorseMs int64 `json:"endorseMs"`
	CommitMs  int64 `json:"commitMs"`
	VisibleMs int64 `json:"visibleMs"`
	// AllVisibleMs is until every organisation's database showed it. The
	// next transaction is endorsed by other orgs' Lite Peers, which read
	// their own org's state, so the API waits for all of them.
	AllVisibleMs int64 `json:"allVisibleMs"`
	// Retries counts resends to the ordering service.
	Retries int             `json:"retries,omitempty"`
	Payload json.RawMessage `json:"result,omitempty"`
}

// OK reports whether the transaction committed.
func (r Result) OK() bool { return r.Outcome == Committed }

// Org is one organisation's gateway peer.
type Org struct {
	MSP      string
	Endpoint string // Lite Peer host:port
	Hostname string // TLS server name
}

// Signer names one client identity: an org and a cryptogen user directory.
type Signer struct {
	MSP  string `json:"msp"`
	User string `json:"user"` // e.g. User1@banka.jaal.test
}

func (s Signer) String() string { return s.MSP + "/" + s.User }

// Visibility waits until an org's state database shows a committed
// transaction (T4).
type Visibility interface {
	WaitTx(ctx context.Context, msp, ws, txID string) error
}

// Client holds the connections and identities.
type Client struct {
	dir, channel, chaincode string
	conns                   map[string]*grpc.ClientConn
	vis                     Visibility

	mu  sync.Mutex
	ids map[Signer]*ident

	// TransientEndorsers, if set, names the organisations that endorse a
	// write carrying transient (private) data for a caller in a given org.
	// The gateway will not send transient data to an org outside the
	// collection unless the endorsers are named explicitly; naming them
	// keeps the competing bank's peers out of the transaction while still
	// meeting the 3-of-4 policy.
	TransientEndorsers func(callerMSP string) []string
}

type ident struct {
	certPEM []byte
	gw      *client.Gateway
	ct      *client.Contract
}

// Connect dials each org's Lite Peer. Identities are loaded lazily from
// <dir>/clients/<MSP>/<user>/{cert.pem,key.pem}.
func Connect(dir, channel, chaincode string, orgs []Org, vis Visibility) (*Client, error) {
	c := &Client{dir: dir, channel: channel, chaincode: chaincode, conns: map[string]*grpc.ClientConn{}, ids: map[Signer]*ident{}, vis: vis}
	for _, o := range orgs {
		ca, err := os.ReadFile(filepath.Join(dir, "clients", o.MSP, "tls-ca.crt"))
		if err != nil {
			return nil, fmt.Errorf("%s TLS CA: %w", o.MSP, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("%s: bad TLS CA", o.MSP)
		}
		conn, err := grpc.NewClient(o.Endpoint, grpc.WithTransportCredentials(credentials.NewClientTLSFromCert(pool, o.Hostname)))
		if err != nil {
			return nil, fmt.Errorf("%s gateway: %w", o.MSP, err)
		}
		c.conns[o.MSP] = conn
	}
	return c, nil
}

// Close releases every connection.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.ids {
		id.gw.Close()
	}
	for _, conn := range c.conns {
		conn.Close()
	}
}

func (c *Client) ident(s Signer) (*ident, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id, ok := c.ids[s]; ok {
		return id, nil
	}
	conn, ok := c.conns[s.MSP]
	if !ok {
		return nil, fmt.Errorf("no gateway for %s", s.MSP)
	}
	d := filepath.Join(c.dir, "clients", s.MSP, s.User)
	certPEM, err := os.ReadFile(filepath.Join(d, "cert.pem"))
	if err != nil {
		return nil, err
	}
	cert, err := identity.CertificateFromPEM(certPEM)
	if err != nil {
		return nil, err
	}
	xid, err := identity.NewX509Identity(s.MSP, cert)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(d, "key.pem"))
	if err != nil {
		return nil, err
	}
	pk, err := identity.PrivateKeyFromPEM(keyPEM)
	if err != nil {
		return nil, err
	}
	sign, err := identity.NewPrivateKeySign(pk)
	if err != nil {
		return nil, err
	}
	gw, err := client.Connect(xid, client.WithSign(sign), client.WithHash(hash.SHA256), client.WithClientConnection(conn),
		client.WithEvaluateTimeout(15*time.Second), client.WithEndorseTimeout(30*time.Second),
		client.WithSubmitTimeout(15*time.Second), client.WithCommitStatusTimeout(60*time.Second))
	if err != nil {
		return nil, err
	}
	// The chaincode identifies callers by the SHA-256 of the identity bytes
	// the gateway sends, which is the certificate as PEM.
	pem, err := identity.CertificateToPEM(cert)
	if err != nil {
		return nil, err
	}
	id := &ident{certPEM: pem, gw: gw, ct: gw.GetNetwork(c.channel).GetContract(c.chaincode)}
	c.ids[s] = id
	return id, nil
}

// IdentityBytes is the certificate the network sees for s.
func (c *Client) IdentityBytes(s Signer) ([]byte, error) {
	id, err := c.ident(s)
	if err != nil {
		return nil, err
	}
	return id.certPEM, nil
}

// Evaluate runs a query on the caller's own Lite Peer. A refusal comes back
// as a *codes.Error.
func (c *Client) Evaluate(ctx context.Context, s Signer, fn string, req any) (json.RawMessage, error) {
	id, err := c.ident(s)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out, err := id.ct.EvaluateWithContext(ctx, fn, client.WithArguments(string(b)))
	if err != nil {
		if ce, _ := describe(err); ce != nil {
			return nil, ce
		}
		return nil, err
	}
	return out, nil
}

// Pending is an endorsed transaction not yet ordered. Endorsing two against
// the same state and then submitting both is how a race is staged.
type Pending struct {
	res Result
	ws  string
	s   Signer
	tx  *client.Transaction
}

// Result is the attempt so far.
func (p *Pending) Result() Result { return p.res }

// Endorsed reports whether endorsement succeeded.
func (p *Pending) Endorsed() bool { return p.tx != nil }

// Endorse simulates fn on endorsing peers and collects signatures.
func (c *Client) Endorse(ctx context.Context, s Signer, ws, fn string, req any, transient map[string][]byte) *Pending {
	p := &Pending{res: Result{Fn: fn}, ws: ws, s: s}
	id, err := c.ident(s)
	if err != nil {
		p.fail(Failed, "", err.Error())
		return p
	}
	b, err := json.Marshal(req)
	if err != nil {
		p.fail(Failed, codes.BadRequest, err.Error())
		return p
	}
	opts := []client.ProposalOption{client.WithArguments(string(b))}
	if len(transient) > 0 {
		opts = append(opts, client.WithTransient(transient))
		if c.TransientEndorsers != nil {
			if orgs := c.TransientEndorsers(s.MSP); len(orgs) > 0 {
				opts = append(opts, client.WithEndorsingOrganizations(orgs...))
			}
		}
	}
	prop, err := id.ct.NewProposal(fn, opts...)
	if err != nil {
		p.fail(Failed, "", err.Error())
		return p
	}
	p.res.TxID = prop.TransactionID()
	t0 := time.Now()
	tx, err := prop.EndorseWithContext(ctx)
	p.res.EndorseMs = time.Since(t0).Milliseconds()
	if err != nil {
		if ce, _ := describe(err); ce != nil {
			p.fail(Rejected, ce.Code, ce.Detail)
		} else {
			_, msg := describe(err)
			p.fail(Failed, "", msg)
		}
		return p
	}
	p.tx = tx
	if r := tx.Result(); len(r) > 0 && json.Valid(r) {
		p.res.Payload = r
	}
	return p
}

func (p *Pending) fail(outcome string, code codes.Code, detail string) {
	p.res.Outcome, p.res.Code, p.res.Detail = outcome, code, detail
	if info, ok := codes.Lookup(code); ok {
		p.res.Reason = info.Reason
	}
}

// Submit orders an endorsed transaction, waits for validation, then waits
// until the caller's own state database shows it.
func (c *Client) Submit(ctx context.Context, p *Pending) Result {
	if p.tx == nil {
		return p.res
	}
	res := p.res
	t0 := time.Now()
	// Ordering can fail while an orderer is down or Raft elects a new
	// leader. Resending the same signed transaction is safe: it has the
	// same ID, so it can commit at most once.
	var commit *client.Commit
	var err error
	for attempt := 0; ; attempt++ {
		commit, err = p.tx.SubmitWithContext(ctx)
		if err == nil || attempt == 5 || ctx.Err() != nil {
			break
		}
		res.Retries++
		time.Sleep(time.Duration(500*(attempt+1)) * time.Millisecond)
	}
	if err != nil {
		_, msg := describe(err)
		res.Outcome, res.Detail, res.Payload = Failed, "ordering: "+msg, nil
		return res
	}
	st, err := commit.StatusWithContext(ctx)
	res.CommitMs = time.Since(t0).Milliseconds()
	if err != nil {
		_, msg := describe(err)
		res.Outcome, res.Detail, res.Payload = Failed, "validation: "+msg, nil
		return res
	}
	res.Block = st.BlockNumber
	if !st.Successful {
		res.Outcome, res.Code, res.Payload = Invalid, codes.Code(st.Code.String()), nil
		if info, ok := codes.Lookup(res.Code); ok {
			res.Reason = info.Reason
		} else {
			res.Reason = "Drunix validation marked the transaction invalid; nothing was written."
		}
		return res
	}
	t1 := time.Now()
	if c.vis != nil {
		if err := c.vis.WaitTx(ctx, p.s.MSP, p.ws, res.TxID); err != nil {
			res.Outcome, res.Detail = Failed, "committed, but not yet visible in "+p.s.MSP+"'s state database: "+err.Error()
			return res
		}
	}
	res.VisibleMs = time.Since(t1).Milliseconds()
	res.Outcome = Committed
	if c.vis != nil {
		var wg sync.WaitGroup
		var mu sync.Mutex
		var lag []string
		for msp := range c.conns {
			if msp == p.s.MSP {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := c.vis.WaitTx(ctx, msp, p.ws, res.TxID); err != nil {
					mu.Lock()
					lag = append(lag, msp)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		res.AllVisibleMs = time.Since(t1).Milliseconds()
		if len(lag) > 0 {
			res.Detail = "committed; not yet visible in " + strings.Join(lag, ", ")
		}
	}
	return res
}

// Do endorses and submits.
func (c *Client) Do(ctx context.Context, s Signer, ws, fn string, req any, transient map[string][]byte) Result {
	return c.Submit(ctx, c.Endorse(ctx, s, ws, fn, req, transient))
}

// describe extracts a catalogued chaincode refusal from a gateway error, or
// a short message for an infrastructure failure. The chaincode sends its
// refusals as codes.Error JSON inside each endorser's error detail.
func describe(err error) (*codes.Error, string) {
	texts := []string{err.Error()}
	if st, ok := status.FromError(err); ok {
		for _, d := range st.Details() {
			if ed, ok := d.(interface{ GetMessage() string }); ok {
				texts = append(texts, ed.GetMessage())
			}
		}
	}
	var te *client.TransactionError
	if errors.As(err, &te) {
		for _, d := range te.Details() {
			texts = append(texts, d.GetMessage())
		}
	}
	for _, t := range texts {
		i, j := strings.Index(t, `{"code"`), strings.LastIndex(t, "}")
		if i >= 0 && j > i {
			if ce := codes.Parse(t[i : j+1]); ce.Code != codes.Internal || strings.Contains(t[i:j+1], `"INTERNAL"`) {
				return ce, ce.Error()
			}
		}
	}
	msg := texts[0]
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "DeadlineExceeded"):
		msg = "the network did not respond in time"
	case strings.Contains(msg, "Unavailable") || strings.Contains(msg, "connection refused"):
		msg = "a Drunix node is unreachable"
	}
	return nil, msg
}
