package contract

// ClientHost is a best-effort label for the host application or orchestrator
// that launched the inbound client (such as Lody, Paseo or T3 Code), derived from
// local HTTP headers, MCP tool catalogs, and orchestration envelopes. It is
// local display and grouping metadata only, never forwarded upstream.
type ClientHost string

const (
	ClientHostLody   ClientHost = "lody"
	ClientHostPaseo  ClientHost = "paseo"
	ClientHostT3Code ClientHost = "t3_code"
)

func (host ClientHost) Valid() bool {
	switch host {
	case ClientHostLody, ClientHostPaseo, ClientHostT3Code:
		return true
	default:
		return false
	}
}
