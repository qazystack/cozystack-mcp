package cozy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	authnv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Identity says which cluster this server instance talks to and as whom. It never holds a credential: only names,
// the API address and the way the kubeconfig user authenticates. It is what error messages and cluster_info show.
type Identity struct {
	ClusterName string   `json:"clusterName,omitempty" jsonschema:"label given with --cluster-name (default: the kubeconfig cluster name)"`
	Kubeconfig  string   `json:"kubeconfig,omitempty" jsonschema:"kubeconfig file(s) in use, or in-cluster"`
	Context     string   `json:"context,omitempty"`
	Cluster     string   `json:"cluster,omitempty" jsonschema:"cluster entry of the kubeconfig"`
	Server      string   `json:"server,omitempty" jsonschema:"API server address"`
	User        string   `json:"user,omitempty" jsonschema:"user entry of the kubeconfig"`
	Auth        string   `json:"auth,omitempty" jsonschema:"how that user authenticates: exec plugin, bearer token, client certificate, ..."`
	ExecCommand string   `json:"execCommand,omitempty" jsonschema:"credential plugin command, if any"`
	As          string   `json:"as,omitempty" jsonschema:"impersonated user (--as)"`
	AsGroups    []string `json:"asGroups,omitempty" jsonschema:"impersonated groups (--as-group)"`
}

// String is the short form used in error messages.
func (i Identity) String() string {
	var p []string
	add := func(k, v string) {
		if v != "" {
			p = append(p, k+"="+v)
		}
	}
	add("cluster", i.name())
	add("server", i.Server)
	add("context", i.Context)
	add("user", i.User)
	add("auth", i.Auth)
	if i.As != "" {
		add("as", i.As+" groups "+strings.Join(i.AsGroups, ","))
	}
	add("kubeconfig", i.Kubeconfig)
	return strings.Join(p, ", ")
}

func (i Identity) name() string {
	if i.ClusterName != "" {
		return i.ClusterName
	}
	return i.Cluster
}

func describeAuth(a *clientcmdapi.AuthInfo) (auth, execCmd string) {
	switch {
	case a == nil:
		return "none", ""
	case a.Exec != nil:
		return "exec plugin " + a.Exec.Command, a.Exec.Command
	case a.Token != "" || a.TokenFile != "":
		return "bearer token", ""
	case a.ClientCertificate != "" || len(a.ClientCertificateData) > 0:
		return "client certificate", ""
	case a.AuthProvider != nil:
		return "auth provider " + a.AuthProvider.Name, ""
	case a.Username != "":
		return "basic auth", ""
	}
	return "none", ""
}

// Identity returns a copy of the instance's identity.
func (c *Client) Identity() Identity { return c.id }

// Explain turns a Kubernetes client error into one that says which cluster and identity failed and how to fix it.
// Every tool error goes through it, so a broken credential plugin or an expired token is not mistaken for a missing app.
func (c *Client) Explain(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s", explain(c.id, err))
}

func explain(id Identity, err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	where := " [" + id.String() + "]"
	var netErr net.Error
	var dnsErr *net.DNSError
	switch {
	case strings.Contains(low, "getting credentials") || strings.Contains(low, "exec plugin") || strings.Contains(low, "executable ") && strings.Contains(low, "exit code"):
		plugin := id.ExecCommand
		if plugin == "" {
			plugin = "(see the kubeconfig user)"
		}
		return "CREDENTIALS FAILED before reaching the cluster: the kubeconfig user " + q(id.User) + " gets its token from the credential plugin " +
			q(plugin) + ", and the plugin failed. Nothing is wrong with the application you asked about. Fix: run the plugin by hand and read its error " +
			"(identity provider reachable from this host and not behind an extra login wall? client or user still exists? secret file present and valid? " +
			"was the cluster or its identity provider reinstalled?), or start this server with another -kubeconfig / -context. Original error: " + msg + where
	case apierrors.IsUnauthorized(err) || strings.Contains(low, "unauthorized"):
		return "NOT AUTHENTICATED (401): the API server rejected the credentials of kubeconfig user " + q(id.User) + " (" + id.Auth + "). " +
			"Usual causes: the token expired or was revoked; the cluster was reinstalled and no longer trusts this issuer, client or certificate. " +
			"Fix: renew the credentials (log in again or re-issue the kubeconfig for this cluster), or use another -kubeconfig / -context. Original error: " + msg + where
	case apierrors.IsForbidden(err):
		return "FORBIDDEN (403): the identity is authenticated but may not do this. Cozystack grants access per tenant namespace through the groups " +
			"<tenant>-view / -use / -admin / -super-admin; ask the platform owner for the missing role instead of switching to a more privileged kubeconfig. " +
			"Original error: " + msg + where
	case strings.Contains(low, "x509") || strings.Contains(low, "certificate signed by unknown authority") || strings.Contains(low, "tls:"):
		return "TLS FAILED: the server certificate does not match the CA or name in the kubeconfig. Usual causes: the cluster was reinstalled (new CA), " +
			"or the address now points at something else (an ingress, a tunnel to another cluster). Fix: refresh the cluster entry of the kubeconfig. Original error: " + msg + where
	case strings.Contains(low, "could not find the requested resource") || strings.Contains(low, "no matches for kind"):
		return "NOT A COZYSTACK API: " + q(id.Server) + " answered, but does not serve this Cozystack resource. Either the address is not the Kubernetes API " +
			"of a Cozystack cluster (an ingress or another service answers there), or this Cozystack version does not have the resource. Original error: " + msg + where
	case errors.As(err, &dnsErr) || strings.Contains(low, "no such host"):
		return "CLUSTER UNREACHABLE: the API server name of " + q(id.Server) + " does not resolve. Check the cluster entry of the kubeconfig and DNS. Original error: " + msg + where
	case strings.Contains(low, "connection refused") || strings.Contains(low, "i/o timeout") || strings.Contains(low, "context deadline exceeded") ||
		strings.Contains(low, "no route to host") || strings.Contains(low, "network is unreachable") || errors.As(err, &netErr):
		return "CLUSTER UNREACHABLE: no answer from " + q(id.Server) + ". Check that the tunnel or VPN to this cluster is up and that the address is right. Original error: " + msg + where
	case apierrors.IsNotFound(err) || apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		return msg // ordinary API answers about the object: the identity is fine
	}
	if _, ok := err.(apierrors.APIStatus); ok {
		return msg + where
	}
	return msg
}

func q(s string) string {
	if s == "" {
		return `"(unknown)"`
	}
	return `"` + s + `"`
}

// Info is the answer of cluster_info and of the -check flag.
type Info struct {
	Identity
	DefaultNamespace string   `json:"defaultNamespace,omitempty"`
	Username         string   `json:"username,omitempty" jsonschema:"who the API server says we are (SelfSubjectReview)"`
	Groups           []string `json:"groups,omitempty"`
	KubernetesVer    string   `json:"kubernetesVersion,omitempty"`
	AppKinds         int      `json:"appKinds" jsonschema:"number of ApplicationDefinitions the identity can see"`
	TenantHost       string   `json:"tenantHost,omitempty" jsonschema:"DNS apex of the default tenant namespace"`
	Problems         []string `json:"problems,omitempty" jsonschema:"what does not work, with the fix"`
}

// Info checks the connection step by step. It never fails: problems are listed in the result.
func (c *Client) Info(ctx context.Context) Info {
	out := Info{Identity: c.id, DefaultNamespace: c.Namespace}
	kinds, err := c.Kinds(ctx, false)
	if err != nil {
		out.Problems = append(out.Problems, c.Explain(err).Error())
		return out
	}
	out.AppKinds = len(kinds)
	if c.kube != nil {
		if v, err := c.kube.Discovery().ServerVersion(); err == nil {
			out.KubernetesVer = v.GitVersion
		}
		if r, err := c.kube.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authnv1.SelfSubjectReview{}, metav1.CreateOptions{}); err == nil {
			out.Username, out.Groups = r.Status.UserInfo.Username, r.Status.UserInfo.Groups
		}
	}
	if c.Namespace != "" {
		out.TenantHost = c.TenantHost(ctx, c.Namespace)
	}
	return out
}
