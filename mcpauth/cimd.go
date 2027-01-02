package mcpauth

import (
	"encoding/json"
	"net/http"
)

// ClientMetadataDocument is the JSON body an authorization server fetches when
// CIMD names the client. client_id must equal the document's own URL and
// redirect_uris must list exactly the callbacks the login presents: the
// authorization server compares both.
type ClientMetadataDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// LoopbackRedirectURIs are the loopback callbacks a sign-in presents: the fixed
// port a recorded credential names (DefaultLoopbackRedirect) and the two
// port-less forms, for which RFC 8252 §7.3 has the authorization server accept
// any port.
var LoopbackRedirectURIs = []string{DefaultLoopbackRedirect, "http://127.0.0.1/callback", "http://localhost/callback"}

// NewClientMetadataDocument builds the document for one public origin.
// selfURL is the document's own URL, which is also its client_id.
func NewClientMetadataDocument(selfURL string, redirectURIs []string) ClientMetadataDocument {
	return ClientMetadataDocument{
		ClientID:                selfURL,
		ClientName:              "harness",
		RedirectURIs:            redirectURIs,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	}
}

// ClientMetadataHandler serves the document. Mount it on a GET pattern. It holds
// no secret and is the one route served outside the tailnet login gate, because
// an authorization server fetching it has no Tailscale identity.
//
// The document is strings and slices of strings, so marshaling cannot fail.
func ClientMetadataHandler(doc ClientMetadataDocument) http.Handler {
	body, _ := json.Marshal(doc)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	})
}
