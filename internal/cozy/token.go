package cozy

import (
	"crypto/sha256"
	"encoding/hex"

	"k8s.io/client-go/rest"
)

// BaseConfig loads the cluster address and CA (from a kubeconfig or in-cluster), to be combined with each caller's token.
func BaseConfig(kubeconfig, context string) (*rest.Config, string, Identity, error) {
	return restConfig(kubeconfig, context)
}

// ForToken returns a client that authenticates as the bearer of token: every credential from the base config is dropped,
// so the server never acts with its own identity on behalf of an HTTP caller.
func ForToken(base *rest.Config, id Identity, token, namespace string) (*Client, error) {
	cfg := rest.AnonymousClientConfig(base) // keeps host + TLS CA, drops all credentials
	cfg.BearerToken = token
	cfg.UserAgent = "cozystack-mcp"
	id.User, id.Auth, id.ExecCommand = "caller "+CallerID(token), "the HTTP caller's bearer token", ""
	return fromConfig(cfg, namespace, id)
}

// CallerID is a stable, non-reversible id of a bearer token (binds confirmation tokens to the caller who planned).
func CallerID(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:8])
}
