package server

import "encoding/json"

// allowedMessageRoles is the whitelist of message roles forwarded as-is.
// OpenAI's newer "developer" role is not accepted by the Zen upstream, so
// any role outside this set is rewritten to "system" before forwarding.
var allowedMessageRoles = map[string]bool{
	"user":      true,
	"assistant": true,
	"system":    true,
	"tool":      true,
}

// sanitizeMessageRoles rewrites every message role outside the whitelist to
// "system". When no rewrite is needed it returns the original bytes verbatim,
// keeping whitelisted-only requests byte-exact on the wire; otherwise it
// re-marshals the body — key order may differ, but the JSON stays
// semantically identical. Malformed bodies pass through untouched.
func sanitizeMessageRoles(body []byte) []byte {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return body
	}
	msgsRaw, ok := top["messages"]
	if !ok {
		return body
	}
	var msgs []json.RawMessage
	if err := json.Unmarshal(msgsRaw, &msgs); err != nil {
		return body
	}

	changed := false
	for i, raw := range msgs {
		fixed, ok := fixMessageRole(raw)
		if !ok {
			continue
		}
		msgs[i] = fixed
		changed = true
	}
	if !changed {
		return body
	}

	fixedMsgs, err := json.Marshal(msgs)
	if err != nil {
		return body
	}
	top["messages"] = fixedMsgs
	out, err := json.Marshal(top)
	if err != nil {
		return body
	}
	return out
}

// fixMessageRole returns raw rewritten with role "system" when its role is
// outside the whitelist; ok is false when the message needs no rewrite
// (allowed role, missing role, or non-string role).
func fixMessageRole(raw json.RawMessage) (json.RawMessage, bool) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, false
	}
	roleRaw, ok := msg["role"]
	if !ok {
		return nil, false
	}
	var role string
	if err := json.Unmarshal(roleRaw, &role); err != nil {
		return nil, false
	}
	if allowedMessageRoles[role] {
		return nil, false
	}
	msg["role"] = json.RawMessage(`"system"`)
	fixed, err := json.Marshal(msg)
	if err != nil {
		return nil, false
	}
	return fixed, true
}
