# mcpauth

Discovers an MCP server's OAuth setup and registers a client for it, trying a published client metadata document first, then dynamic registration, then asking a person.

## Register a client for an MCP server

```go
package main

import (
	"context"
	"fmt"

	"github.com/seriousben/agent-pieces/mcpauth"
)

func main() {
	ctx := context.Background()

	// The order the spec asks for: a client already on file, then the caller's
	// own client id, then a public metadata document, then dynamic
	// registration, then an error telling the caller to ask a person.
	res, err := mcpauth.Register(ctx, mcpauth.Options{
		Endpoint:          "https://mcp.example.com/mcp",
		ClientMetadataURL: "https://agent.example.com/oauth/client.json",
	})
	if err != nil {
		// *mcpauth.NeedsClientError means no automatic client is available:
		// prompt for a client id and call again with Options.Supplied.
		panic(err)
	}
	fmt.Println(res.Client.Kind, res.AuthorizationURL, res.TokenURL, res.Scopes)
}
```

## Serve the client metadata document

```go
// The document's own URL is its client_id. Serve it from that URL, outside any
// login gate: the authorization server fetching it has no session.
doc := mcpauth.NewClientMetadataDocument("https://agent.example.com/oauth/client.json", mcpauth.LoopbackRedirectURIs)
http.Handle("/oauth/client.json", mcpauth.ClientMetadataHandler(doc))
```

## Look up the authorization server without registering

```go
// Discovery alone: where a sign-in sends a person, and whether the server can
// be signed in to at all.
disc, err := mcpauth.Discover(ctx, "https://mcp.example.com/mcp")
fmt.Println(disc.Issuer, disc.RegistrationEndpoint)
```

## Normalize a resource URI

```go
// The RFC 8707 audience for a server: lowercase scheme and host, no query, no
// fragment, no trailing slash, so two spellings of one server agree.
uri, err := mcpauth.CanonicalResourceURI("HTTPS://mcp.example.com/mcp/")
```
