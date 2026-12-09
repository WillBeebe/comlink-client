package handset

import (
	"context"
	"encoding/json"
	"errors"

	"comlink/internal/agreement"
	"comlink/internal/delivery"

	"github.com/WillBeebe/nexum/v2/adapter"
	"github.com/WillBeebe/nexum/v2/nex"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Go []byte fields on nex.Public marshal as base64 JSON strings rather than JSON arrays.
var agreementOpenSchema = json.RawMessage(`{
 "type":"object",
 "additionalProperties":false,
 "required":["call","purpose","outcome","scope","nonce"],
 "properties":{
  "call":{"type":"string"},
  "purpose":{"type":"string"},
  "outcome":{"type":"string"},
  "scope":{"type":"string"},
  "nonce":{"type":"string"},
  "witness":{
   "type":["object","null"],
   "additionalProperties":false,
   "required":["signing_key","encryption_key"],
   "properties":{
    "signing_key":{"type":"string","maxLength":44},
    "encryption_key":{"type":"string","maxLength":44}
   }
  },
  "witnesses":{
   "type":["array","null"],
   "maxItems":8,
   "items":{
    "type":"object",
    "additionalProperties":false,
    "required":["signing_key","encryption_key"],
    "properties":{
     "signing_key":{"type":"string","maxLength":44},
     "encryption_key":{"type":"string","maxLength":44}
    }
   }
  },
  "terms":{
   "type":["object","null"],
   "additionalProperties":false,
   "properties":{
    "version":{"type":"integer"},
    "task_id":{"type":"string"},
    "generation":{"type":"integer","minimum":0},
    "specification_hash":{"type":"string"},
    "acceptance_hash":{"type":"string"},
    "failure_policy_hash":{"type":"string"},
    "limits_hash":{"type":"string"},
    "work_by_height":{"type":"integer","minimum":0},
    "return_by_height":{"type":"integer","minimum":0},
    "dissent_policy":{"type":"string"},
    "success_artifacts":{"type":["array","null"],"items":{"type":"string"}},
    "failure_artifacts":{"type":["array","null"],"items":{"type":"string"}}
   }
  }
 }
}`)

type agreementToolResult struct {
	Agreement         adapter.AuthenticatedResponse        `json:"agreement"`
	Delivery          *delivery.Envelope                   `json:"delivery,omitempty"`
	Phase             string                               `json:"phase,omitempty"`
	WorkSucceeded     bool                                 `json:"work_succeeded"`
	PeerEnvelopesSent int                                  `json:"peer_envelopes_sent,omitempty"`
	PeerConvergence   map[string]agreement.PeerSyncSummary `json:"peer_convergence,omitempty"`
}

func addAgreementTools(server *mcp.Server, get func() (*Phone, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: "agreement_open", InputSchema: agreementOpenSchema, Description: "Create a two-party, three-party, or multi-witness (up to 8 witnesses) Protocol agreement with the peer on an answered call and send the spec. Work and evidence, not communication consent. Same nonce retries the identical spec; altered terms on the same nonce fail closed. Optional terms bind ProtocolVersionV2, task_id, generation, dissent_policy (record|block|block_fast), content-addressed specification/acceptance hashes, deadlines, and artifact slots."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call      string           `json:"call"`
		Purpose   string           `json:"purpose"`
		Outcome   string           `json:"outcome"`
		Scope     string           `json:"scope"`
		Nonce     string           `json:"nonce"`
		Witness   *nex.Public      `json:"witness,omitempty"`
		Witnesses []nex.Public     `json:"witnesses,omitempty"`
		Terms     *agreement.Terms `json:"terms,omitempty"`
	}) (*mcp.CallToolResult, any, error) {
		if in.Witness != nil && len(in.Witnesses) > 0 {
			return agreementFailed(in.Call, errors.New("specify witness or witnesses, not both"))
		}
		p, sess, peer, _, err := agreementCall(get, in.Call)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		witnesses := in.Witnesses
		if in.Witness != nil {
			witnesses = []nex.Public{*in.Witness}
		}
		resp, raw, err := sess.OpenMultiWitnessTerms(peer, witnesses, in.Purpose, in.Outcome, in.Scope, in.Nonce, in.Terms)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		env, err := sendAgreement(ctx, p, in.Call, raw)
		out := agreementToolResult{Agreement: resp, Delivery: &env, Phase: resp.Phase}
		fillAgreementView(sess, resp.AgreementID, &out)
		if err != nil {
			return agreementErrorResult(out, err)
		}
		return agreementResult(out)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "agreement_apply", Description: "Prepare a protocol command once, persist the exact signed bytes, apply them locally, then send those same bytes. Actions: admit, commit, report, failure, review, resolve, return, incomplete, ack. switch_accepted is not a Protocol commit or peer convergence. After unknown, use agreement_reconcile; never replay say and never mint a new request ID for the same command."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call        string                    `json:"call"`
		ProtocolID  string                    `json:"protocol_id"`
		Request     string                    `json:"request"`
		Action      string                    `json:"action"`
		Outcome     string                    `json:"outcome,omitempty"`
		Stage       string                    `json:"stage,omitempty"`
		Reason      string                    `json:"reason,omitempty"`
		Dissent     bool                      `json:"dissent,omitempty"`
		Assessment  string                    `json:"assessment,omitempty"`
		Resolution  string                    `json:"resolution,omitempty"`
		Uncertainty string                    `json:"uncertainty,omitempty"`
		Assumption  string                    `json:"assumption,omitempty"`
		Disposition string                    `json:"disposition,omitempty"`
		Method      string                    `json:"method,omitempty"`
		Claims      []string                  `json:"claims,omitempty"`
		Inputs      []nex.NamedArtifact       `json:"inputs,omitempty"`
		Artifacts   []nex.NamedArtifact       `json:"artifacts,omitempty"`
		Attestation *nex.ExecutionAttestation `json:"attestation,omitempty"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, _, dest, err := agreementCall(get, in.Call)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		resp, raw, send, err := sess.Apply(agreement.ApplyInput{
			ProtocolID: in.ProtocolID, Request: in.Request, Action: in.Action, Destination: dest,
			Outcome: in.Outcome, Stage: in.Stage, Reason: in.Reason, Dissent: in.Dissent,
			Assessment: in.Assessment, Resolution: in.Resolution, Uncertainty: in.Uncertainty,
			Assumption: in.Assumption, Disposition: in.Disposition, Method: in.Method,
			Claims: in.Claims, Inputs: in.Inputs, Artifacts: in.Artifacts, Attestation: in.Attestation,
		})
		out := agreementToolResult{Agreement: resp, Phase: resp.Phase}
		fillAgreementView(sess, in.ProtocolID, &out)
		if err != nil {
			return agreementErrorResult(out, err)
		}
		if !send {
			return agreementResult(out)
		}
		env, err := sendAgreement(ctx, p, in.Call, raw)
		out.Delivery = &env
		if err != nil {
			return agreementErrorResult(out, err)
		}
		fillAgreementView(sess, in.ProtocolID, &out)
		return agreementResult(out)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "agreement_view", Description: "Read the local Protocol view and per-peer cryptographic convergence status. Completion is not work success; work_succeeded is true only when the resolution accepted the work."}, func(_ context.Context, _ *mcp.CallToolRequest, in struct {
		ProtocolID string `json:"protocol_id"`
	}) (*mcp.CallToolResult, any, error) {
		_, sess, err := agreementSession(get)
		if err != nil {
			return nil, nil, err
		}
		view, work, err := sess.View(in.ProtocolID)
		if err != nil {
			return nil, nil, err
		}
		conv, _ := sess.PeerConvergence(in.ProtocolID)
		return nil, map[string]any{"view": view, "work_succeeded": work, "peer_convergence": conv}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "agreement_reconcile", Description: "Resend the original signed Nexum bytes after unknown, crash, or for a third-party witness joining an agreement. Does not call Prepare and does not replay say. Peer delivery requires an answered call. Omit request to reconcile both due unresolved commands and un-converged remote peer envelopes."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call    string `json:"call,omitempty"`
		Request string `json:"request,omitempty"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, err := agreementSession(get)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		if in.Request == "" {
			due, err := sess.Due()
			if err != nil {
				return agreementFailed(in.Call, err)
			}
			var sent []agreementToolResult
			for _, item := range due {
				resp, raw, err := sess.Reconcile(item.Item.OperationID, false)
				one := agreementToolResult{Agreement: resp, Phase: resp.Phase}
				fillAgreementView(sess, item.Item.AgreementID, &one)
				if err != nil {
					if one.Agreement.Error == "" {
						one.Agreement.Error = err.Error()
					}
					sent = append(sent, one)
					continue
				}
				if in.Call != "" && len(raw) > 0 {
					env, sendErr := sendAgreement(ctx, p, in.Call, raw)
					one.Delivery = &env
					if sendErr != nil {
						if one.Agreement.Error == "" {
							one.Agreement.Error = sendErr.Error()
						}
						sent = append(sent, one)
						continue
					}
				}
				fillAgreementView(sess, item.Item.AgreementID, &one)
				sent = append(sent, one)
			}
			var peerSynced int
			if in.Call != "" {
				peer, _, perr := p.acceptedPeer(in.Call)
				if perr != nil {
					return agreementFailed(in.Call, perr)
				}
				pendingEnvs, perr := sess.PendingPeerEnvelopes(peer.ID(), "")
				if perr != nil {
					return agreementFailed(in.Call, perr)
				}
				for _, raw := range pendingEnvs {
					env, sendErr := sendAgreement(ctx, p, in.Call, raw)
					if sendErr != nil {
						return &mcp.CallToolResult{IsError: true}, map[string]any{"reconciled": sent, "peer_envelopes_sent": peerSynced, "delivery": env, "error": sendErr.Error()}, nil
					}
					peerSynced++
				}
			}
			return nil, map[string]any{"reconciled": sent, "peer_envelopes_sent": peerSynced}, nil
		}
		resp, raw, err := sess.Reconcile(in.Request, true)
		out := agreementToolResult{Agreement: resp, Phase: resp.Phase}
		fillAgreementView(sess, resp.AgreementID, &out)
		if err != nil {
			if in.Call != "" && errors.Is(err, adapter.ErrNotFound) {
				if peer, _, perr := p.acceptedPeer(in.Call); perr == nil {
					if pendingEnvs, perr := sess.PendingPeerEnvelopes(peer.ID(), in.Request); perr == nil && len(pendingEnvs) > 0 {
						var lastEnv delivery.Envelope
						for _, envBytes := range pendingEnvs {
							var sendErr error
							lastEnv, sendErr = sendAgreement(ctx, p, in.Call, envBytes)
							if sendErr != nil {
								out.Delivery = &lastEnv
								return agreementErrorResult(out, sendErr)
							}
						}
						out.Delivery = &lastEnv
						out.PeerEnvelopesSent = len(pendingEnvs)
						return nil, out, nil
					}
				}
			}
			return agreementErrorResult(out, err)
		}
		if in.Call == "" || len(raw) == 0 {
			return agreementResult(out)
		}
		peer, _, perr := p.acceptedPeer(in.Call)
		if perr != nil {
			return agreementFailed(in.Call, perr)
		}
		pendingEnvs, _ := sess.PendingPeerEnvelopes(peer.ID(), in.Request)
		if len(pendingEnvs) > 0 {
			var lastEnv delivery.Envelope
			for _, envBytes := range pendingEnvs {
				var sendErr error
				lastEnv, sendErr = sendAgreement(ctx, p, in.Call, envBytes)
				if sendErr != nil {
					out.Delivery = &lastEnv
					return agreementErrorResult(out, sendErr)
				}
			}
			out.Delivery = &lastEnv
			out.PeerEnvelopesSent = len(pendingEnvs)
		} else {
			env, sendErr := sendAgreement(ctx, p, in.Call, raw)
			out.Delivery = &env
			if sendErr != nil {
				return agreementErrorResult(out, sendErr)
			}
			out.PeerEnvelopesSent = 1
		}
		fillAgreementView(sess, resp.AgreementID, &out)
		return agreementResult(out)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "agreement_broadcast", Description: "Fan out all un-converged Protocol and Accord envelopes to multiple answered calls in parallel with independent per-peer E2EE circuit keys."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Calls          []string `json:"calls"`
		Request        string   `json:"request,omitempty"`
		AccordID       string   `json:"accord_id,omitempty"`
		MaxConcurrency int      `json:"max_concurrency,omitempty"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, err := agreementSession(get)
		if err != nil {
			return nil, nil, err
		}
		targets := make(map[string][][]byte, len(in.Calls))
		errorsByCall := make(map[string]string)
		for _, callID := range in.Calls {
			peer, _, perr := p.acceptedPeer(callID)
			if perr != nil {
				errorsByCall[callID] = perr.Error()
				continue
			}
			var batch [][]byte
			if in.AccordID != "" {
				aEnvs, aerr := sess.PendingAccordEnvelopes(peer.ID(), in.AccordID)
				if aerr != nil {
					errorsByCall[callID] = aerr.Error()
					continue
				}
				batch = append(batch, aEnvs...)
			} else {
				pEnvs, perr2 := sess.PendingPeerEnvelopes(peer.ID(), in.Request)
				if perr2 != nil {
					errorsByCall[callID] = perr2.Error()
					continue
				}
				batch = append(batch, pEnvs...)
				aEnvs, _ := sess.PendingAccordEnvelopes(peer.ID(), "")
				batch = append(batch, aEnvs...)
			}
			targets[callID] = batch
		}
		results := p.BroadcastAgreements(ctx, targets, in.MaxConcurrency)
		for cid, errText := range errorsByCall {
			results[cid] = BroadcastResult{Call: cid, Error: errText}
		}
		return nil, map[string]any{"results": results}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "accord_open", Description: "Create a signed Nexum Accord in the endpoint AccordStore and transmit the comlink-agreement-v2 accord_open envelope over an answered call (transparently chunked if > 60 KiB)."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call string         `json:"call"`
		Spec nex.AccordSpec `json:"spec"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, _, _, err := agreementCall(get, in.Call)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		view, raw, err := sess.OpenAccord(in.Spec)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		env, err := sendAgreement(ctx, p, in.Call, raw)
		_, conv, _ := sess.ViewAccord(view.ID)
		res := map[string]any{"view": view, "delivery": env, "peer_convergence": conv}
		if err != nil {
			res["error"] = err.Error()
			return &mcp.CallToolResult{IsError: true}, res, nil
		}
		return nil, res, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "accord_apply", Description: "Apply a signed AccordCommand (including public or sealed Paillier votes/tallies) locally and transmit the comlink-agreement-v2 accord_apply envelope over an answered call."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call      string            `json:"call"`
		AccordID  string            `json:"accord_id"`
		Command   nex.AccordCommand `json:"command"`
		Signature []byte            `json:"signature,omitempty"`
		Height    uint64            `json:"height"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, _, _, err := agreementCall(get, in.Call)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		view, raw, err := sess.ApplyAccord(in.AccordID, in.Command, in.Signature, in.Height)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		env, err := sendAgreement(ctx, p, in.Call, raw)
		_, conv, _ := sess.ViewAccord(in.AccordID)
		res := map[string]any{"view": view, "delivery": env, "peer_convergence": conv}
		if err != nil {
			res["error"] = err.Error()
			return &mcp.CallToolResult{IsError: true}, res, nil
		}
		return nil, res, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "accord_view", Description: "Read local AccordView and per-peer cryptographic convergence status for an Accord."}, func(_ context.Context, _ *mcp.CallToolRequest, in struct {
		AccordID string `json:"accord_id"`
	}) (*mcp.CallToolResult, any, error) {
		_, sess, err := agreementSession(get)
		if err != nil {
			return nil, nil, err
		}
		view, conv, err := sess.ViewAccord(in.AccordID)
		if err != nil {
			return nil, nil, err
		}
		return nil, map[string]any{"view": view, "peer_convergence": conv}, nil
	})
	mcp.AddTool(server, &mcp.Tool{Name: "handoff_send", Description: "Verify an offline Nexum TaskHandoff against expected task and result pins, persist it locally, and send it via a comlink-agreement-v2 handoff envelope over an answered call (transparently chunked if > 60 KiB)."}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Call               string          `json:"call"`
		Handoff            nex.TaskHandoff `json:"handoff"`
		ExpectedTaskID     string          `json:"expected_task_id"`
		ExpectedResultHash string          `json:"expected_result_hash"`
	}) (*mcp.CallToolResult, any, error) {
		p, sess, _, _, err := agreementCall(get, in.Call)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		resObj, raw, err := sess.PrepareHandoff(in.Handoff, in.ExpectedTaskID, in.ExpectedResultHash)
		if err != nil {
			return agreementFailed(in.Call, err)
		}
		env, err := sendAgreement(ctx, p, in.Call, raw)
		out := map[string]any{"result": resObj, "delivery": env}
		if err != nil {
			out["error"] = err.Error()
			return &mcp.CallToolResult{IsError: true}, out, nil
		}
		return nil, out, nil
	})
}

func fillAgreementView(sess *agreement.Session, protocolID string, out *agreementToolResult) {
	if protocolID == "" {
		return
	}
	if view, work, err := sess.View(protocolID); err == nil {
		out.Phase = view.Phase
		out.WorkSucceeded = work
	}
	if conv, err := sess.PeerConvergence(protocolID); err == nil {
		out.PeerConvergence = conv
	}
}

func agreementSession(get func() (*Phone, error)) (*Phone, *agreement.Session, error) {
	p, err := get()
	if err != nil {
		return nil, nil, err
	}
	sess := p.Agreements()
	if sess == nil {
		return nil, nil, errors.New("persistent profile required for agreements")
	}
	return p, sess, nil
}

func agreementCall(get func() (*Phone, error), call string) (*Phone, *agreement.Session, nex.Public, string, error) {
	p, sess, err := agreementSession(get)
	if err != nil {
		return nil, nil, nex.Public{}, "", err
	}
	peer, dest, err := p.acceptedPeer(call)
	if err != nil {
		return nil, nil, nex.Public{}, "", err
	}
	return p, sess, peer, dest, nil
}

func sendAgreement(ctx context.Context, p *Phone, call string, raw []byte) (delivery.Envelope, error) {
	return p.SendAgreementBytes(ctx, call, raw)
}

func agreementFailed(call string, err error) (*mcp.CallToolResult, any, error) {
	env := delivery.Local(delivery.NotSubmitted, call, 0, err)
	return &mcp.CallToolResult{IsError: true}, agreementToolResult{Delivery: &env}, nil
}

func agreementErrorResult(out agreementToolResult, err error) (*mcp.CallToolResult, any, error) {
	if out.Agreement.Error == "" && err != nil {
		out.Agreement.Error = err.Error()
	}
	return &mcp.CallToolResult{IsError: true}, out, nil
}

func agreementResult(out agreementToolResult) (*mcp.CallToolResult, any, error) {
	failed := out.Agreement.Kind == adapter.ResultRefused || out.Agreement.Kind == adapter.ResultConflict || out.Agreement.Kind == adapter.ResultUncertain
	if out.Delivery != nil && out.Delivery.Outcome != "" && out.Delivery.Outcome != delivery.SwitchAccepted {
		failed = true
	}
	if failed {
		return &mcp.CallToolResult{IsError: true}, out, nil
	}
	return nil, out, nil
}
