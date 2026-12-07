// Package agreement keeps a private Protocol store and adapter outbox beside a
// handset profile. Signed Nexum commands ride inside encrypted agree packets. Speech does not.
package agreement

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/WillBeebe/nexum/v2/adapter"
	"github.com/WillBeebe/nexum/v2/nex"
)

const (
	magic         = "comlink-agreement-v1\n"
	magicV2       = "comlink-agreement-v2\n"
	version       = 1
	versionV2     = 2
	ackSignDomain = "comlink-agreement-ack/v1"
)

const (
	kindOpen        = "open"
	kindApply       = "apply"
	kindAck         = "ack"
	kindHandoff     = "handoff"
	kindAccordOpen  = "accord_open"
	kindAccordApply = "accord_apply"
)

// AckPayload is signed by the receiving endpoint after durably applying an open,
// apply, accord, or handoff envelope to its local store. It contains zero speech.
type AckPayload struct {
	ProtocolID  string `json:"protocol_id"`
	CommandHash string `json:"command_hash"`
	ReceiptHead string `json:"receipt_head"`
	Phase       string `json:"phase"`
}

// Envelope is the versioned object carried inside an encrypted agree packet.
// It binds an agreement/accord/task ID, command hash, and sender public key.
// Speech never uses this prefix.
type Envelope struct {
	Version            int                `json:"version"`
	Kind               string             `json:"kind"`
	ProtocolID         string             `json:"protocol_id"`
	Spec               *nex.ProtocolSpec  `json:"spec,omitempty"`
	Signed             []byte             `json:"signed,omitempty"`
	Ack                *AckPayload        `json:"ack,omitempty"`
	AckSignature       []byte             `json:"ack_signature,omitempty"`
	Handoff            *nex.TaskHandoff   `json:"handoff,omitempty"`
	ExpectedTaskID     string             `json:"expected_task_id,omitempty"`
	ExpectedResultHash string             `json:"expected_result_hash,omitempty"`
	AccordSpec         *nex.AccordSpec    `json:"accord_spec,omitempty"`
	AccordCmd          *nex.AccordCommand `json:"accord_cmd,omitempty"`
	AccordSig          []byte             `json:"accord_sig,omitempty"`
	Sender             nex.Public         `json:"sender"`
	CommandHash        string             `json:"command_hash"`
}

func IsEnvelope(plain []byte) bool {
	return bytes.HasPrefix(plain, []byte(magic)) || bytes.HasPrefix(plain, []byte(magicV2))
}

func encode(env Envelope) ([]byte, error) {
	prefix := magic
	env.Version = version
	switch env.Kind {
	case kindHandoff, kindAccordOpen, kindAccordApply:
		prefix = magicV2
		env.Version = versionV2
	}
	body, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(prefix)+len(body))
	out = append(out, prefix...)
	out = append(out, body...)
	return out, nil
}

func decode(plain []byte) (Envelope, error) {
	var body []byte
	var wantVersion int
	switch {
	case bytes.HasPrefix(plain, []byte(magic)):
		body = plain[len(magic):]
		wantVersion = version
	case bytes.HasPrefix(plain, []byte(magicV2)):
		body = plain[len(magicV2):]
		wantVersion = versionV2
	default:
		return Envelope{}, errNotEnvelope
	}
	var env Envelope
	if err := json.Unmarshal(body, &env); err != nil || env.Version != wantVersion {
		return Envelope{}, adapter.ErrForeign
	}
	if env.Sender.Validate() != nil || env.ProtocolID == "" || env.CommandHash == "" {
		return Envelope{}, adapter.ErrForeign
	}
	switch env.Kind {
	case kindOpen:
		if env.Spec == nil || len(env.Signed) != 0 || env.Ack != nil || env.Handoff != nil || env.AccordSpec != nil || env.AccordCmd != nil {
			return Envelope{}, adapter.ErrForeign
		}
	case kindApply:
		if env.Spec != nil || len(env.Signed) == 0 || env.Ack != nil || env.Handoff != nil || env.AccordSpec != nil || env.AccordCmd != nil {
			return Envelope{}, adapter.ErrForeign
		}
	case kindAck:
		if env.Spec != nil || len(env.Signed) != 0 || env.Ack == nil || len(env.AckSignature) == 0 ||
			env.Ack.ProtocolID != env.ProtocolID || env.Ack.CommandHash != env.CommandHash || env.Ack.ReceiptHead == "" {
			return Envelope{}, adapter.ErrForeign
		}
		if err := nex.Verify(env.Sender, ackSignDomain, *env.Ack, env.AckSignature); err != nil {
			return Envelope{}, adapter.ErrForeign
		}
	case kindHandoff:
		if wantVersion != versionV2 || env.Handoff == nil || env.ExpectedTaskID == "" || env.ExpectedResultHash == "" ||
			env.Spec != nil || len(env.Signed) != 0 || env.Ack != nil || env.AccordSpec != nil || env.AccordCmd != nil {
			return Envelope{}, adapter.ErrForeign
		}
	case kindAccordOpen:
		if wantVersion != versionV2 || env.AccordSpec == nil ||
			env.Spec != nil || len(env.Signed) != 0 || env.Ack != nil || env.Handoff != nil || env.AccordCmd != nil {
			return Envelope{}, adapter.ErrForeign
		}
	case kindAccordApply:
		if wantVersion != versionV2 || env.AccordCmd == nil || len(env.AccordSig) == 0 ||
			env.Spec != nil || len(env.Signed) != 0 || env.Ack != nil || env.Handoff != nil || env.AccordSpec != nil {
			return Envelope{}, adapter.ErrForeign
		}
	default:
		return Envelope{}, adapter.ErrForeign
	}
	return env, nil
}

var errNotEnvelope = errors.New("agreement: not an agreement envelope")
