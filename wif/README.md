# wif

Signs OIDC tokens and exchanges them for Google Cloud access tokens without a cloud SDK.

## Exchange a workload identity

```go
package main

import (
	"context"
	"crypto/ecdsa"
	"time"

	"github.com/seriousben/agent-pieces/wif"
)

func exchange(ctx context.Context, key *ecdsa.PrivateKey) (string, time.Time, error) {
	cfg := wif.Config{
		ProjectNumber: "123456789",
		PoolID:        "ci",
		ProviderID:    "oidc",
		Issuer:        "https://issuer.example.com",
		Subject:       "build:123",
		Key:           key,
	}

	// Exchange makes a five-minute subject token and trades it at Google's STS.
	return cfg.Exchange(ctx)
}
```
