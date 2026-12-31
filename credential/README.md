# credential

Loads age-encrypted secrets with declarative per-host injection strategies, and writes new ones as a plaintext policy beside a ciphertext value.

## Load a credentials directory

```go
package main

import (
	"fmt"
	"log"

	"github.com/seriousben/agent-pieces/credential"
)

func main() {
	// One age key decrypts every <name>.age file in the directory.
	identity, err := credential.ResolveIdentity(
		credential.NewKeyringSource("my-agent"),
		credential.NewEnvSource(),
	)
	if err != nil {
		log.Fatal(err)
	}

	store, err := credential.LoadFromDir("credentials", identity)
	if err != nil {
		log.Fatal(err)
	}

	// The secret stays in memory and is never written back out.
	for _, name := range store.Names() {
		c := store.ByName(name)
		fmt.Println(name, c.Description, len(c.Strategies), c.Value != "")
	}
}
```

## Write a credential for a server

```go
package main

import (
	"fmt"
	"log"

	"github.com/seriousben/agent-pieces/credential"
)

func main() {
	identity, err := credential.GenerateIdentity()
	if err != nil {
		log.Fatal(err)
	}

	// Writes credentials/grafana.yaml, and credentials/grafana.age holding the
	// encrypted token. A rules_only credential writes no .age file at all.
	wrote, err := credential.WriteMCPCredential("credentials", credential.MCPCredentialSpec{
		Name:        "grafana",
		Endpoint:    "https://grafana.example.com/mcp",
		Description: "Grafana dashboards",
		Auth:        credential.MCPAuthBearer,
		Token:       "glsa_example",
	}, identity.Recipient(), false)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(wrote)
}
```

## Shape of a credential file

```yaml
# credentials/grafana.yaml: readable without the key.
description: Grafana dashboards
read_policy: allow
write_policy: require_approval
mcp_endpoints:
  - /mcp
strategies:
  # The host is what the strategy matches; the value stays in grafana.age.
  - kind: bearer
    host: grafana.example.com
```
