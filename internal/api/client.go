package api

import "strings"

// ClientLabelHeader is the name of the header that carries a client-chosen
// label for requests (design request-client-label.md). The label is read by
// trackRequest and stored on the usage row; it is never forwarded to the
// model server and never changes request handling.
const ClientLabelHeader = "X-Client-Label"

// maxClientLabel is the maximum allowed length of a client label in bytes.
const maxClientLabel = 128

// clientLabel validates the X-Client-Label header value: after trimming
// spaces, 1 to maxClientLabel characters, each a letter, a digit, '.',
// '-', '_', ':' or '/'. Anything else is ignored (the request is served
// exactly as without the header and logged without a label).
func clientLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > maxClientLabel {
		return ""
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_', r == ':', r == '/':
		default:
			return ""
		}
	}
	return v
}
