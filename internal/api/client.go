package api

import "strings"

// The request log names the client of each request (design
// request-client-label.md) from what a standard OpenAI-compatible request
// already carries, nothing Potluck-specific:
//
//  1. the body's "user" field, when it is a valid name;
//  2. else the product of the User-Agent header, lowercased: "pi/1.7.0 (...)"
//     is "pi", "curl/8.17.0" is "curl"; when the product's version is a word,
//     as in "OpenAI/Python 3.63.0" (the official SDKs), it is joined:
//     "openai-python";
//  3. else nothing.
//
// The name is only recorded and shown: it never changes how a request is
// handled, queued, placed or allowed, and nothing is added to or removed from
// what is sent to the model server.

// maxClient is the longest client name, in bytes.
const maxClient = 64

// validClient: 1 to maxClient characters, each a letter, a digit, '.', '-',
// '_', ':' or '/'.
func validClient(v string) bool {
	if v == "" || len(v) > maxClient {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_', r == ':', r == '/':
		default:
			return false
		}
	}
	return true
}

// clientName is the client of a request whose body's "user" is user ("" when
// absent or not a string) and whose User-Agent is agent.
func clientName(user, agent string) string {
	if u := strings.TrimSpace(user); validClient(u) {
		return u
	}
	return agentProduct(agent)
}

// agentProduct is the first product of a User-Agent, lowercased ("" when
// there is none or it is not a valid name).
func agentProduct(agent string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(agent), " ")
	product, version, _ := strings.Cut(first, "/")
	name := product
	if version != "" && (version[0] >= 'a' && version[0] <= 'z' || version[0] >= 'A' && version[0] <= 'Z') {
		name = product + "-" + version
	}
	name = strings.ToLower(name)
	if !validClient(name) {
		return ""
	}
	return name
}
