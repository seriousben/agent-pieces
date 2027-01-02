// Package mcpauth runs MCP OAuth discovery and client registration for an MCP
// server a person wants to add. It stores no secret; the caller writes what it
// returns where it keeps its credentials.
package mcpauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// Client kinds, in the order the spec requires a client to try them. The kind is
// recorded in the credential file.
const (
	KindRecorded = "recorded"
	KindCIMD     = "cimd"
	KindDCR      = "dcr"
	KindSupplied = "supplied"
)

// DefaultLoopbackRedirect is the callback a client registered without a public
// ingress presents. The port is fixed because the authorization server has this
// exact URI on file.
const DefaultLoopbackRedirect = "http://127.0.0.1:41729/callback"

// probeTimeout bounds each discovery request.
const probeTimeout = 30 * time.Second

// Client is one registration: the id, the secret the server issued (empty for a
// public client), and the callback on file.
type Client struct {
	ID          string
	Secret      string
	RedirectURI string
	// Kind is how the client was obtained: recorded, cimd, dcr, or supplied.
	Kind string
}

// Discovery is an MCP server's authorization metadata.
type Discovery struct {
	// Resource is the RFC 8707 audience: the server's canonical URI.
	Resource string
	Issuer   string
	// AuthorizationURL and TokenURL are the endpoints the login uses.
	AuthorizationURL string
	TokenURL         string
	// Scopes is what the first request asks for: the challenge's scope, else
	// the protected resource's scopes_supported, else none.
	Scopes []string
	// ClientIDMetadataSupported is client_id_metadata_document_supported.
	ClientIDMetadataSupported bool
	// RegistrationEndpoint is the DCR endpoint, or "".
	RegistrationEndpoint string
	// TokenEndpointAuthMethodsSupported is the authorization server's advertised
	// client authentication methods. Empty means it did not advertise a list.
	TokenEndpointAuthMethodsSupported []string
}

// Options is one discovery and registration run.
type Options struct {
	// Endpoint is the MCP server's streamable HTTP URL.
	Endpoint string
	// RedirectURI is the callback the login presents. Empty uses
	// DefaultLoopbackRedirect.
	RedirectURI string
	// ClientMetadataURL is the document's public HTTPS URL, which is also its
	// client_id. Empty disables CIMD: a host with no public origin has nothing
	// to serve.
	ClientMetadataURL string
	// Recorded is the client already in the credential file.
	Recorded *Client
	// Supplied is a client id a person gave.
	Supplied *Client
}

// Result is one completed run: what the authorization server said, and the
// client to use.
type Result struct {
	Discovery
	Client Client
}

// NeedsClientError reports that no recorded client, CIMD, nor DCR is available,
// so a person must supply a client id.
type NeedsClientError struct {
	Discovery *Discovery
}

func (e *NeedsClientError) Error() string {
	return fmt.Sprintf("the authorization server at %s offers neither client metadata documents nor dynamic registration: supply a client id", e.Discovery.Issuer)
}

// Discover finds the authorization server behind an MCP endpoint and its
// metadata, without registering anything.
//
// It is what an add needs when the sign-in belongs to pi: pi chooses and
// registers its own client at sign-in, and the caller only records where the
// server sends a person and whether one is reachable at all.
func Discover(ctx context.Context, endpoint string) (*Discovery, error) {
	if endpoint == "" {
		return nil, errors.New("an mcp endpoint is required")
	}
	return discover(ctx, discoveryClient(ctx, endpoint), endpoint)
}

// discoveryClient is what discovery dials with.
//
// The SDK refuses a request whose address resolves into a private or shared
// range. That is the right default for a server nobody chose, and wrong here: an
// operator adds a tailnet or LAN server on purpose, and its authorization server
// lives on the same private network. So an endpoint the SDK would refuse gets a
// transport that dials what it resolved, which is how the SDK opts out of its
// address check (oauthex.newDiscoveryClient takes a transport with a DialContext
// as it is), and a public endpoint keeps the check.
func discoveryClient(ctx context.Context, endpoint string) *http.Client {
	hc := &http.Client{Timeout: probeTimeout}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || !needsOwnDialer(ctx, u.Hostname()) {
		return hc
	}
	hc.Transport = &http.Transport{
		DialContext: (&net.Dialer{Timeout: probeTimeout, KeepAlive: 30 * time.Second}).DialContext,
	}
	return hc
}

// needsOwnDialer reports whether discovery has to dial for itself because the
// endpoint resolves into a range the SDK refuses. A host that does not resolve
// needs none: its dial fails with its own error.
func needsOwnDialer(ctx context.Context, host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return refusedAddress(ip)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return false
	}
	for _, ip := range addrs {
		if refusedAddress(ip) {
			return true
		}
	}
	return false
}

// refusedAddress reports whether the SDK would refuse an address: private,
// link-local, multicast, unspecified, or the shared space a tailnet uses. It
// allows loopback, so this does too.
func refusedAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	return sharedSpace.Contains(ip)
}

// ownNetworkSuffixes are names DNS hands back inside one network: a tailnet's
// MagicDNS, mDNS, home.arpa, and the internal zone a private resolver serves.
var ownNetworkSuffixes = []string{".ts.net", ".local", ".home.arpa", ".internal"}

// OnOwnNetwork reports whether host is one only this machine's own network
// reaches: a private, link-local, or tailnet address literal, or a name under a
// private suffix.
//
// It reads the name and never resolves it, because a caller can ask while a
// session is starting and that must not wait on DNS.
func OnOwnNetwork(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return refusedAddress(ip)
	}
	if host == "localhost" {
		return true
	}
	for _, suffix := range ownNetworkSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// sharedSpace is 100.64.0.0/10, which a tailnet hands out.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// Register probes, discovers, and registers, in the order the spec requires.
// It returns a *NeedsClientError when the only remaining step is to ask a
// person; the caller prompts and calls again with Options.Supplied.
func Register(ctx context.Context, opts Options) (*Result, error) {
	if opts.Endpoint == "" {
		return nil, errors.New("an mcp endpoint is required")
	}
	redirect := opts.RedirectURI
	if redirect == "" {
		redirect = DefaultLoopbackRedirect
	}

	hc := discoveryClient(ctx, opts.Endpoint)
	disc, err := discover(ctx, hc, opts.Endpoint)
	if err != nil {
		return nil, err
	}

	client, err := opts.register(ctx, hc, disc, redirect)
	if err != nil {
		return nil, err
	}
	return &Result{Discovery: *disc, Client: *client}, nil
}

// register picks a client in the spec's priority order: a recorded one, then
// CIMD when the server advertises it and the caller has a public document to
// point at, then DCR, then a person.
func (o Options) register(ctx context.Context, hc *http.Client, disc *Discovery, redirect string) (*Client, error) {
	switch {
	case o.Recorded != nil:
		c := *o.Recorded
		c.Kind = KindRecorded
		if c.RedirectURI == "" {
			c.RedirectURI = redirect
		}
		return &c, nil

	case o.Supplied != nil:
		c := *o.Supplied
		c.Kind = KindSupplied
		if c.RedirectURI == "" {
			c.RedirectURI = redirect
		}
		return &c, nil

	case disc.ClientIDMetadataSupported && o.ClientMetadataURL != "":
		// Nothing is registered: the document URL is the client_id, and its
		// redirect_uris is the callback the caller presents.
		return &Client{ID: o.ClientMetadataURL, RedirectURI: redirect, Kind: KindCIMD}, nil

	case disc.RegistrationEndpoint != "":
		resp, err := oauthex.RegisterClient(ctx, disc.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
			RedirectURIs:            []string{redirect},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			ClientName:              "harness",
			Scope:                   strings.Join(disc.Scopes, " "),
		}, hc)
		if err != nil {
			return nil, fmt.Errorf("registering a client with %s: %w", disc.Issuer, err)
		}
		return &Client{ID: resp.ClientID, Secret: resp.ClientSecret, RedirectURI: redirect, Kind: KindDCR}, nil
	}

	return nil, &NeedsClientError{Discovery: disc}
}

// discover walks the spec's order: challenge, protected resource metadata, then
// authorization server metadata.
func discover(ctx context.Context, hc *http.Client, endpoint string) (*Discovery, error) {
	resource, err := CanonicalResourceURI(endpoint)
	if err != nil {
		return nil, err
	}

	challenge, err := probe(ctx, hc, endpoint)
	if err != nil {
		return nil, err
	}

	prm, err := protectedResourceMetadata(ctx, hc, endpoint, resource, challenge)
	if err != nil {
		return nil, err
	}

	disc := &Discovery{Resource: resource}
	if prm != nil {
		disc.Scopes = prm.ScopesSupported
	}
	if challenge.scope != "" {
		// The challenge's scope is authoritative for the first request.
		disc.Scopes = strings.Fields(challenge.scope)
	}

	issuer := ""
	if prm != nil && len(prm.AuthorizationServers) > 0 {
		issuer = prm.AuthorizationServers[0]
	}
	if issuer == "" {
		// Nothing named a server, so the resource's origin is the fallback.
		u, err := url.Parse(resource)
		if err != nil {
			return nil, fmt.Errorf("parsing resource %q: %w", resource, err)
		}
		issuer = u.Scheme + "://" + u.Host
	}

	asm, err := auth.GetAuthServerMetadata(ctx, issuer, hc)
	if err != nil {
		return nil, fmt.Errorf("authorization server metadata for %s: %w", issuer, err)
	}
	if asm == nil {
		return nil, fmt.Errorf("no authorization server metadata found for %s", issuer)
	}
	if !supportsS256(asm.CodeChallengeMethodsSupported) {
		// The flow only ever sends S256. The SDK refuses an absent field; this
		// catches a list that omits S256.
		return nil, fmt.Errorf("authorization server %s does not support PKCE with S256 (code_challenge_methods_supported: %v): refusing to continue", issuer, asm.CodeChallengeMethodsSupported)
	}

	disc.Issuer = issuer
	disc.AuthorizationURL = asm.AuthorizationEndpoint
	disc.TokenURL = asm.TokenEndpoint
	disc.ClientIDMetadataSupported = asm.ClientIDMetadataDocumentSupported
	disc.RegistrationEndpoint = asm.RegistrationEndpoint
	disc.TokenEndpointAuthMethodsSupported = asm.TokenEndpointAuthMethodsSupported
	return disc, nil
}

// challenge is what an unauthenticated probe learned from WWW-Authenticate.
type challenge struct {
	resourceMetadata string
	scope            string
}

// probe sends one unauthenticated initialize and reads the challenge. A server
// that answers with a result needs no OAuth, which is an error here: an OAuth
// credential for it would send a token nobody asked for.
func probe(ctx context.Context, hc *http.Client, endpoint string) (challenge, error) {
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"harness","version":"1"}}}`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(initialize))
	if err != nil {
		return challenge{}, fmt.Errorf("building the probe: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := hc.Do(req)
	if err != nil {
		return challenge{}, fmt.Errorf("probing %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return challenge{}, fmt.Errorf("%s answered without a credential, so it does not need an OAuth one", endpoint)
	default:
		return challenge{}, fmt.Errorf("%s answered %s to an unauthenticated request; the MCP authorization spec expects 401", endpoint, resp.Status)
	}

	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if err != nil {
		return challenge{}, fmt.Errorf("parsing the WWW-Authenticate challenge from %s: %w", endpoint, err)
	}
	for _, c := range challenges {
		if c.Scheme != "bearer" {
			continue
		}
		return challenge{
			resourceMetadata: c.Params["resource_metadata"],
			scope:            c.Params["scope"],
		}, nil
	}
	// A 401 with no bearer challenge is still protected; discovery falls back to
	// the well-known URIs.
	return challenge{}, nil
}

// protectedResourceMetadata fetches RFC 9728 metadata from the challenge's URL,
// else the well-known URI at the endpoint path, then at the root.
func protectedResourceMetadata(ctx context.Context, hc *http.Client, endpoint, resource string, ch challenge) (*oauthex.ProtectedResourceMetadata, error) {
	if ch.resourceMetadata != "" {
		prm, err := oauthex.GetProtectedResourceMetadata(ctx, ch.resourceMetadata, resource, hc)
		if err != nil {
			return nil, fmt.Errorf("protected resource metadata at %s: %w", ch.resourceMetadata, err)
		}
		return prm, nil
	}

	for _, candidate := range protectedResourceMetadataURLs(endpoint) {
		prm, err := oauthex.GetProtectedResourceMetadata(ctx, candidate, resource, hc)
		if err != nil {
			return nil, fmt.Errorf("protected resource metadata at %s: %w", candidate, err)
		}
		if prm != nil {
			return prm, nil
		}
	}
	return nil, nil
}

// protectedResourceMetadataURLs builds the well-known URIs: the endpoint path
// appended to the prefix, then the root. The SDK's builders are private.
func protectedResourceMetadataURLs(endpoint string) []string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil
	}
	origin := u.Scheme + "://" + u.Host
	var out []string
	if path := strings.Trim(u.Path, "/"); path != "" {
		out = append(out, origin+"/.well-known/oauth-protected-resource/"+path)
	}
	return append(out, origin+"/.well-known/oauth-protected-resource")
}

// supportsS256 reports whether the advertised PKCE methods include S256.
func supportsS256(methods []string) bool {
	for _, m := range methods {
		if strings.EqualFold(m, "S256") {
			return true
		}
	}
	return false
}

// CanonicalResourceURI is the RFC 8707 audience: lowercase scheme and host, the
// path, no fragment, no trailing slash. Two spellings of one server must not
// mint two audiences.
func CanonicalResourceURI(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("endpoint %q is not a URL: %w", endpoint, err)
	}
	if u.Host == "" {
		return "", fmt.Errorf("endpoint %q has no host", endpoint)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	u.RawQuery = ""
	u.RawFragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "/" {
		u.Path = ""
	}
	return u.String(), nil
}
