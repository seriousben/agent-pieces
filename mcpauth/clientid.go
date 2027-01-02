package mcpauth

import (
	"net/url"

	"github.com/seriousben/agent-pieces/credential"
)

// SignInClientID is the configured client id pi presents for one server. A
// person-supplied client wins. Otherwise a host document applies where its
// authorization server can fetch it: a publicDocument is reachable from
// anywhere, and any other document is served on this host's ingress alone, so
// only a server on this host's own network gets it.
func SignInClientID(serverURL string, strategy *credential.Strategy, clientMetadataURL string, publicDocument bool) string {
	if strategy == nil {
		return ""
	}
	// A client registered dynamically by an older version is not carried forward: it
	// was registered for a callback this sign-in no longer presents.
	if strategy.Registration == "supplied" && strategy.ClientID != "" {
		return strategy.ClientID
	}
	if !strategy.ClientMetadataDocument {
		return ""
	}
	if publicDocument {
		return clientMetadataURL
	}
	host := ""
	if u, err := url.Parse(serverURL); err == nil {
		host = u.Hostname()
	}
	if !OnOwnNetwork(host) {
		return ""
	}
	return clientMetadataURL
}
