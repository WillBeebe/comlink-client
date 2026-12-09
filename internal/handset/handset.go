// Package handset keeps all speech keys and plaintext at the agent endpoint.
package handset

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"comlink/internal/admission"
	"comlink/internal/agreement"

	"github.com/WillBeebe/nexum/v2/nex"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/WillBeebe/nexum/v2/circuit"
)

type Config struct {
	SubscriberID string             `json:"subscriber_id,omitempty"`
	Audience     string             `json:"audience,omitempty"`
	Identity     circuit.Identity   `json:"identity"`
	Credential   circuit.Credential `json:"credential"`
	Roots        map[string]string  `json:"roots"`
}
type liveCall struct {
	State   circuit.State
	Private *ecdh.PrivateKey
	Key     []byte
	opMu    sync.Mutex
	chunks  *agreement.ChunkAssembler
}

// ConnectOptions configures opt-in handset behavior such as multi-call concurrency
// (MaxCalls in 1..32, default 1) and proactive bearer token rotation before AccessTTL expires.
type ConnectOptions struct {
	MaxCalls       int
	TokenExpiresAt time.Time
	TokenRefresh   func(context.Context) (token string, expiresAt time.Time, err error)
}

// BroadcastResult captures the outcome of sending agreement envelopes on one
// answered call during Phone.BroadcastAgreements.
type BroadcastResult struct {
	Call          string `json:"call"`
	EnvelopesSent int    `json:"envelopes_sent"`
	Sent          bool   `json:"sent,omitempty"`
	Error         string `json:"error,omitempty"`
}
type Event struct {
	Type   string         `json:"type"`
	Call   string         `json:"call,omitempty"`
	Packet circuit.Packet `json:"packet,omitempty"`
	State  *circuit.State `json:"state,omitempty"`
	Text   string         `json:"text,omitempty"`
}
type Phone struct {
	Config       Config
	remote       *mcp.ClientSession
	mu           sync.Mutex
	operations   sync.Mutex
	dialMu       sync.Mutex
	maxCalls     int
	calls        map[string]*liveCall
	notify       func(Event)
	done         chan struct{}
	disconnect   sync.Once
	agreements   *agreement.Session
	packetSubmit func(context.Context, string, string, string) error
}
type authTransport struct {
	base  http.RoundTripper
	token *atomic.Pointer[string]
}

func newTokenStore(token string) *atomic.Pointer[string] {
	store := &atomic.Pointer[string]{}
	trimmed := strings.TrimSpace(token)
	store.Store(&trimmed)
	return store
}

func (t authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header = r.Header.Clone()
	tok := ""
	if t.token != nil {
		if ptr := t.token.Load(); ptr != nil {
			tok = *ptr
		}
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	if r.Method == http.MethodDelete {
		// The SDK's graceful session Close waits for DELETE before canceling
		// its detached transport context. Bound cleanup without timing out SSE.
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		response, err := t.base.RoundTrip(r.WithContext(ctx))
		cancel()
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
			response.Body = http.NoBody
		}
		return response, err
	}
	return t.base.RoundTrip(r)
}
func Connect(ctx context.Context, cfg Config, endpoint, token, ca string, notify func(Event)) (*Phone, error) {
	return ConnectWithOptions(ctx, cfg, endpoint, token, ca, notify, ConnectOptions{})
}

func ConnectWithOptions(ctx context.Context, cfg Config, endpoint, token, ca string, notify func(Event), opts ConnectOptions) (*Phone, error) {
	maxCalls := opts.MaxCalls
	if maxCalls == 0 {
		maxCalls = 1
	}
	if maxCalls < 1 || maxCalls > 32 {
		return nil, errors.New("max_calls must be between 1 and 32")
	}
	public, e := cfg.Identity.Public()
	if e != nil || public.ID() != cfg.Credential.Owner.ID() || cfg.Credential.Admitted(cfg.Roots) != nil {
		return nil, errors.New("invalid endpoint identity or credential")
	}
	u, e := url.Parse(endpoint)
	if e != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/mcp" || (u.Scheme != "https" && (u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("HTTPS /mcp endpoint required (HTTP only on loopback)")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13}
	if ca != "" {
		raw, e := os.ReadFile(ca)
		if e != nil {
			return nil, e
		}
		roots, e := x509.SystemCertPool()
		if e != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(raw) {
			return nil, errors.New("invalid CA")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	tokenStore := newTokenStore(token)
	httpClient := &http.Client{Transport: authTransport{base: transport, token: tokenStore}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") }}
	p := &Phone{Config: cfg, maxCalls: maxCalls, calls: map[string]*liveCall{}, notify: notify, done: make(chan struct{})}
	client := mcp.NewClient(&mcp.Implementation{Name: "comlink-handset", Version: "0.1.0"}, &mcp.ClientOptions{KeepAlive: 10 * time.Second, LoggingMessageHandler: func(ctx context.Context, r *mcp.LoggingMessageRequest) {
		if r.Params.Logger != "comlink.events" {
			return
		}
		raw, _ := json.Marshal(r.Params.Data)
		var event Event
		if json.Unmarshal(raw, &event) == nil {
			p.receive(event)
		}
	}})
	p.remote, e = client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: httpClient}, nil)
	if e != nil {
		return nil, e
	}
	if e = p.remote.SetLoggingLevel(ctx, &mcp.SetLoggingLevelParams{Level: "info"}); e != nil {
		p.Close()
		return nil, e
	}
	regArgs := map[string]any{"credential": cfg.Credential, "proof": circuit.RegistrationProof(cfg.Identity, p.remote.ID())}
	if maxCalls > 1 {
		regArgs["max_calls"] = maxCalls
	}
	if _, e = p.rpc(ctx, "register", regArgs); e != nil {
		p.Close()
		return nil, e
	}
	go func() { _ = p.remote.Wait(); p.disconnected() }()
	if opts.TokenRefresh != nil {
		go p.runTokenRefresh(tokenStore, opts.TokenExpiresAt, opts.TokenRefresh)
	}
	return p, nil
}

func refreshWait(expiresAt time.Time) time.Duration {
	if expiresAt.IsZero() {
		return admission.AccessTTL * 7 / 10
	}
	rem := time.Until(expiresAt)
	if rem <= 0 {
		return 20 * time.Millisecond
	}
	wait := rem * 7 / 10
	if wait < 20*time.Millisecond {
		wait = 20 * time.Millisecond
	}
	return wait
}

func (p *Phone) runTokenRefresh(tokenStore *atomic.Pointer[string], expiresAt time.Time, refresh func(context.Context) (string, time.Time, error)) {
	wait := refreshWait(expiresAt)
	retry := 2 * time.Second
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-timer.C:
		}
		timeout := 15 * time.Second
		if !expiresAt.IsZero() {
			if rem := time.Until(expiresAt); rem > 0 && rem < timeout {
				timeout = rem
			}
		}
		if timeout < 100*time.Millisecond {
			timeout = 100 * time.Millisecond
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), timeout)
		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-p.done:
				cancel()
			case <-stopWatch:
			}
		}()
		nextToken, nextExp, err := refresh(reqCtx)
		nextToken = strings.TrimSpace(nextToken)
		if err == nil && nextToken != "" {
			tokenStore.Store(&nextToken)
			// Proactively ping so the exchange advances s.principal.ExpiresAt
			// immediately even on idle circuits.
			if p.remote != nil {
				_ = p.remote.Ping(reqCtx, nil)
			}
		}
		close(stopWatch)
		cancel()
		if err == nil && nextToken != "" {
			expiresAt = nextExp
			retry = 2 * time.Second
			timer.Reset(refreshWait(expiresAt))
			continue
		}
		delay := retry
		if !expiresAt.IsZero() {
			if rem := time.Until(expiresAt); rem > 0 && rem/3 < delay {
				delay = rem / 3
			}
		}
		if delay < 20*time.Millisecond {
			delay = 20 * time.Millisecond
		}
		if retry < 15*time.Second {
			retry *= 2
			if retry > 15*time.Second {
				retry = 15 * time.Second
			}
		}
		timer.Reset(delay)
	}
}

// Connected reports whether the authenticated remote session remains usable.
// Registration must establish a new session after remote loss.
func (p *Phone) Connected() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *Phone) disconnected() {
	ids, first := p.markDisconnected()
	p.notifyDisconnected(ids, first)
}

func (p *Phone) markDisconnected() (ids []string, first bool) {
	p.disconnect.Do(func() {
		close(p.done)
		ids = p.dropCalls()
		first = true
	})
	return ids, first
}

func (p *Phone) notifyDisconnected(ids []string, first bool) {
	// The once guard protects state changes, never user callbacks. A runtime
	// reacting to closure may itself request another Close.
	if first && p.notify != nil {
		for _, id := range ids {
			p.notify(Event{Type: "closed", Call: id})
		}
		p.notify(Event{Type: "disconnected"})
	}
}

// A failed packet submission may already have changed the remote circuit.
// Retire the session instead of forgetting the only state that could close it.
// State changes precede unlocking; callbacks run after all operation locks.
func (p *Phone) finishOperation(failedSubmission bool) {
	p.finishCallOperation(&p.operations, failedSubmission)
}

func (p *Phone) finishCallOperation(lock *sync.Mutex, failedSubmission bool) {
	if !failedSubmission {
		lock.Unlock()
		return
	}
	ids, first := p.markDisconnected()
	lock.Unlock()
	if p.remote != nil {
		// Close waits for notification handlers. Keep it off a handler's stack;
		// authTransport bounds the remote DELETE even if the gateway stalls.
		go func() { _ = p.remote.Close() }()
	}
	p.notifyDisconnected(ids, first)
}

func (p *Phone) effectiveMaxCalls() int {
	if p.maxCalls <= 0 {
		return 1
	}
	return p.maxCalls
}

func (p *Phone) Close() {
	p.disconnected()
	if p.remote != nil {
		_ = p.remote.Close()
	}
}
func (p *Phone) dropCalls() []string {
	p.mu.Lock()
	ids := make([]string, 0, len(p.calls))
	for id, c := range p.calls {
		clear(c.Key)
		c.Private = nil
		if c.chunks != nil {
			c.chunks.Clear()
			c.chunks = nil
		}
		ids = append(ids, id)
		delete(p.calls, id)
	}
	p.mu.Unlock()
	return ids
}

func (p *Phone) rpc(ctx context.Context, name string, args any) (json.RawMessage, error) {
	if !p.Connected() {
		return nil, errors.New("exchange disconnected; register a fresh session")
	}
	r, e := p.remote.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if e != nil {
		return nil, e
	}
	if r.IsError {
		for _, content := range r.Content {
			if t, ok := content.(*mcp.TextContent); ok {
				return nil, errors.New(t.Text)
			}
		}
		return nil, errors.New("exchange rejected operation")
	}
	if r.StructuredContent != nil {
		return json.Marshal(r.StructuredContent)
	}
	for _, content := range r.Content {
		if t, ok := content.(*mcp.TextContent); ok {
			return []byte(t.Text), nil
		}
	}
	return nil, errors.New("missing result")
}
func (p *Phone) Whois(ctx context.Context, number string) (map[string]any, error) {
	raw, e := p.rpc(ctx, "whois", map[string]string{"number": number})
	if e != nil {
		return nil, e
	}
	var result struct {
		Online     bool               `json:"online"`
		Credential circuit.Credential `json:"credential"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, circuit.ErrInvalid
	}
	if result.Online && (result.Credential.Number != number || result.Credential.Admitted(p.Config.Roots) != nil) {
		return nil, circuit.ErrInvalid
	}
	return map[string]any{"online": result.Online, "credential": result.Credential}, nil
}
func (p *Phone) Dial(ctx context.Context, to string) (string, error) {
	p.dialMu.Lock()
	failedSubmission := false
	defer func() { p.finishCallOperation(&p.dialMu, failedSubmission) }()
	found, e := p.Whois(ctx, to)
	if e != nil {
		return "", e
	}
	if found["online"] != true {
		return "", errors.New("offline: no voicemail")
	}
	peer := found["credential"].(circuit.Credential)
	private, e := circuit.Ephemeral()
	if e != nil {
		return "", e
	}
	packet := circuit.Packet{Kind: "comlink.circuit", Call: circuit.RandomID(), Epoch: circuit.SessionEpoch(p.remote.ID()), From: p.Config.Credential.Number, To: to, Type: "dial", Seq: 1, Key: private.PublicKey().Bytes()}
	packet.Sign(p.Config.Identity)
	state, e := circuit.Open(p.Config.Credential, peer, packet)
	if e != nil {
		return "", e
	}
	p.mu.Lock()
	if len(p.calls) >= p.effectiveMaxCalls() {
		p.mu.Unlock()
		return "", errors.New("busy")
	}
	p.calls[packet.Call] = &liveCall{State: state, Private: private}
	p.mu.Unlock()
	if _, e = p.rpc(ctx, "dial", map[string]any{"packet": packet}); e != nil {
		failedSubmission = true
		return "", e
	}
	return packet.Call, nil
}
func (p *Phone) Act(ctx context.Context, id, action, text string) error {
	p.mu.Lock()
	c := p.calls[id]
	p.mu.Unlock()
	if c == nil {
		return errors.New("closed or unknown circuit")
	}
	c.opMu.Lock()
	failedSubmission := false
	defer func() { p.finishCallOperation(&c.opMu, failedSubmission) }()
	p.mu.Lock()
	c = p.calls[id]
	if c == nil {
		p.mu.Unlock()
		return errors.New("closed or unknown circuit")
	}
	other := c.State.Callee
	if other.Number == p.Config.Credential.Number {
		other = c.State.Caller
	}
	packet := circuit.Packet{Kind: "comlink.circuit", Call: id, Epoch: c.State.Dial.Epoch, From: p.Config.Credential.Number, To: other.Number, Type: action, Seq: c.State.Sequences[p.Config.Credential.Number] + 1, Previous: c.State.Head}
	var e error
	switch action {
	case "answer":
		c.Private, e = circuit.Ephemeral()
		if e == nil {
			packet.Key = c.Private.PublicKey().Bytes()
			packet.Sign(p.Config.Identity)
		}
	case "say", "agree":
		if c.State.Phase != "accepted" {
			p.mu.Unlock()
			return errors.New("recipient has not answered")
		}
		e = circuit.Seal(c.Key, []byte(text), &packet, p.Config.Identity)
	case "reject", "hangup":
		packet.Sign(p.Config.Identity)
	default:
		e = circuit.ErrInvalid
	}
	if e == nil {
		var state circuit.State
		state, e = circuit.Apply(c.State, packet)
		if e == nil {
			if action == "answer" {
				var key []byte
				key, e = circuit.Key(c.Private, state.Dial.Key, state)
				if e == nil {
					c.State = state
					c.Key = key
					c.Private = nil
				}
			} else {
				c.State = state
			}
		}
	}
	p.mu.Unlock()
	if e != nil {
		return e
	}
	_, e = p.rpc(ctx, action, map[string]any{"packet": packet})
	if e != nil {
		failedSubmission = true
	} else if action == "hangup" || action == "reject" {
		p.forget(id)
	}
	return e
}
func (p *Phone) forget(id string) {
	p.mu.Lock()
	if c := p.calls[id]; c != nil {
		clear(c.Key)
		c.Private = nil
		if c.chunks != nil {
			c.chunks.Clear()
			c.chunks = nil
		}
		delete(p.calls, id)
	}
	p.mu.Unlock()
}
func (p *Phone) receive(event Event) {
	// The relay supplies event metadata, never trusted prose. Only a successful
	// authenticated speech decryption below may populate local event text.
	event.Text = ""
	p.mu.Lock()
	if !p.Connected() {
		p.mu.Unlock()
		return
	}
	var e error
	if event.Type == "closed" {
		if c := p.calls[event.Call]; c != nil {
			clear(c.Key)
			c.Private = nil
			if c.chunks != nil {
				c.chunks.Clear()
				c.chunks = nil
			}
			delete(p.calls, event.Call)
		}
		p.mu.Unlock()
		if p.notify != nil {
			p.notify(Event{Type: "closed", Call: event.Call})
		}
		return
	}
	packet := event.Packet
	event.Call = packet.Call
	var agreementPlain []byte
	var agreementSender nex.Public
	var agreements *agreement.Session
	validType := event.Type == "ring" && packet.Type == "dial"
	switch event.Type {
	case "answer", "reject", "say", "agree", "hangup":
		validType = event.Type == packet.Type
	}
	if !validType {
		e = circuit.ErrInvalid
	} else if event.Type == "ring" {
		if event.State == nil || event.State.Caller.Admitted(p.Config.Roots) != nil || event.State.Callee.Owner.ID() != p.Config.Credential.Owner.ID() || event.State.Callee.Number != p.Config.Credential.Number || len(p.calls) >= p.effectiveMaxCalls() {
			e = circuit.ErrInvalid
		} else {
			var state circuit.State
			state, e = circuit.Open(event.State.Caller, event.State.Callee, packet)
			if e == nil {
				p.calls[packet.Call] = &liveCall{State: state}
			}
		}
	} else {
		c := p.calls[packet.Call]
		if c == nil {
			e = circuit.ErrInvalid
		} else {
			var next circuit.State
			next, e = circuit.Apply(c.State, packet)
			if e == nil {
				c.State = next
				switch packet.Type {
				case "answer":
					if c.Private == nil {
						e = circuit.ErrInvalid
					} else {
						c.Key, e = circuit.Key(c.Private, packet.Key, c.State)
						c.Private = nil
					}
				case "say", "agree":
					owner := c.State.Caller.Owner
					if packet.From == c.State.Callee.Number {
						owner = c.State.Callee.Owner
					}
					var text []byte
					text, e = circuit.Unseal(c.Key, packet, owner)
					if e != nil {
						break
					}
					if packet.Type == "agree" || agreement.IsEnvelope(text) || agreement.IsChunk(text) {
						event.Text = ""
						if packet.Type == "agree" && agreement.IsChunk(text) {
							if c.chunks == nil {
								c.chunks = agreement.NewChunkAssembler()
							}
							reassembled, done, cerr := c.chunks.Feed(text)
							if cerr == nil && done && agreement.IsEnvelope(reassembled) {
								agreementPlain = reassembled
								agreementSender = circuitPublicToNex(owner)
								agreements = p.agreements
							}
						} else if agreement.IsEnvelope(text) {
							agreementPlain = append([]byte(nil), text...)
							agreementSender = circuitPublicToNex(owner)
							agreements = p.agreements
						}
						clear(text)
					} else if packet.Type == "say" {
						event.Text = string(text)
					}
				case "reject", "hangup":
					clear(c.Key)
					c.Private = nil
					if c.chunks != nil {
						c.chunks.Clear()
						c.chunks = nil
					}
					delete(p.calls, packet.Call)
				}
			}
		}
	}
	closed := false
	if e != nil {
		if c := p.calls[packet.Call]; c != nil {
			clear(c.Key)
			c.Private = nil
			if c.chunks != nil {
				c.chunks.Clear()
				c.chunks = nil
			}
			delete(p.calls, packet.Call)
			closed = true
		}
	}
	p.mu.Unlock()
	skipNotify := packet.Type == "agree" && agreementPlain == nil
	if e == nil && agreementPlain != nil {
		if agreements == nil {
			skipNotify = true
		} else if _, _, incErr := agreements.IncomingWithAck(agreementPlain, agreementSender); incErr != nil {
			skipNotify = true
		} else {
			event.Type = "agreement"
			event.Text = ""
		}
		clear(agreementPlain)
	}
	if closed && p.notify != nil {
		p.notify(Event{Type: "closed", Call: packet.Call})
	}
	if closed && p.remote != nil {
		// Close waits for notification handlers, so it cannot run on this
		// handler's stack. Dropping the session also ends the peer's circuit.
		go p.Close()
	}
	if e == nil && !skipNotify && p.notify != nil {
		event.State = nil
		event.Packet.Body = nil
		p.notify(event)
	}
}

func (p *Phone) AttachAgreements(s *agreement.Session) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.agreements = s
}

func (p *Phone) Agreements() *agreement.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agreements
}

func (p *Phone) acceptedPeer(call string) (nex.Public, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.calls[call]
	if c == nil || c.State.Phase != "accepted" || len(c.Key) == 0 {
		return nex.Public{}, "", errors.New("answered call required")
	}
	if c.State.Caller.Number == p.Config.Credential.Number {
		return circuitPublicToNex(c.State.Callee.Owner), c.State.Callee.Number, nil
	}
	if c.State.Callee.Number == p.Config.Credential.Number {
		return circuitPublicToNex(c.State.Caller.Owner), c.State.Caller.Number, nil
	}
	return nex.Public{}, "", errors.New("answered call required")
}

func (p *Phone) submit(ctx context.Context, call, action, text string) error {
	if p.packetSubmit != nil {
		return p.packetSubmit(ctx, call, action, text)
	}
	return p.Act(ctx, call, action, text)
}

// SendAgreementBytes sends a signed agreement envelope over an answered call,
// transparently splitting envelopes > 60 KiB (up to 2 MiB) into content-addressed
// comlink-agree-chunk-v1 frames while keeping <= 60 KiB envelopes single-packet.
func (p *Phone) SendAgreementBytes(ctx context.Context, call string, raw []byte) error {
	frames, err := agreement.SplitForWire(raw)
	if err != nil {
		return err
	}
	for _, frame := range frames {
		if sendErr := p.submit(ctx, call, "agree", string(frame)); sendErr != nil {
			return sendErr
		}
	}
	return nil
}

// BroadcastAgreements sends per-call agreement envelopes across multiple
// answered calls in parallel using a bounded worker pool.
func (p *Phone) BroadcastAgreements(ctx context.Context, targets map[string][][]byte, maxConcurrency int) map[string]BroadcastResult {
	results := make(map[string]BroadcastResult, len(targets))
	if len(targets) == 0 {
		return results
	}
	if maxConcurrency <= 0 {
		maxConcurrency = 8
	}
	if maxConcurrency > 32 {
		maxConcurrency = 32
	}
	sem := make(chan struct{}, maxConcurrency)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for callID, envs := range targets {
		wg.Add(1)
		go func(cid string, list [][]byte) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				results[cid] = BroadcastResult{Call: cid, Error: ctx.Err().Error()}
				mu.Unlock()
				return
			}
			res := BroadcastResult{Call: cid}
			for _, raw := range list {
				if err := p.SendAgreementBytes(ctx, cid, raw); err != nil {
					res.Error = err.Error()
					break
				}
				res.EnvelopesSent++
				res.Sent = true
			}
			mu.Lock()
			results[cid] = res
			mu.Unlock()
		}(callID, envs)
	}
	wg.Wait()
	return results
}

func circuitPublicToNex(p circuit.Public) nex.Public {
	return nex.Public{
		Signing:    bytes.Clone(p.Signing),
		Encryption: bytes.Clone(p.Encryption),
	}
}

func circuitIdentityToNex(id circuit.Identity) nex.Identity {
	return nex.Identity{
		Signing:    bytes.Clone(id.Signing),
		Encryption: bytes.Clone(id.Encryption),
	}
}
