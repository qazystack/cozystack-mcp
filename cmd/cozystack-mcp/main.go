// cozystack-mcp: an MCP server for Cozystack. Reads always; writes only with --allow-writes, and then only through
// plan -> human approval -> confirmation token. It acts with the caller's own Kubernetes identity:
//   - stdio: the kubeconfig of the user who runs it;
//   - HTTP (default --auth=passthrough): the bearer token of each HTTP request (e.g. the user's OIDC token that the
//     Kubernetes API accepts). The server's own credentials are never used for a caller.
//
// One instance serves exactly one cluster. For several clusters run one instance per cluster, each with its own
// --kubeconfig / --context and a --cluster-name; the name is shown in the server instructions, in cluster_info, in every plan
// and in every error, and confirmation tokens are bound to it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/qazystack/cozystack-mcp/internal/cozy"
	"github.com/qazystack/cozystack-mcp/internal/guard"
	"github.com/qazystack/cozystack-mcp/internal/plan"
	"github.com/qazystack/cozystack-mcp/internal/tools"
)

var version = "0.6.1"

const instructions = "Cozystack platform tools (cluster_info says which cluster and identity). Read freely. To change anything: run a plan_* tool, show the human the changes and " +
	"findings, and call the write tool with the confirmationToken only after the human approves. Never try to bypass a block. " +
	"An app's Ready condition only means its Helm release installed; check 'operational' for running pods."

func newServer(d *tools.Deps) *mcp.Server {
	ins := instructions
	if n := d.Client.ClusterName(); n != "" {
		ins = "This server instance talks to the Cozystack cluster \"" + n + "\" only. " + ins
	}
	ins += " If a tool reports failed credentials or an unreachable cluster, that is a problem of this server's access, not of the application: report it with the fix it names and do not look for another way in."
	s := mcp.NewServer(&mcp.Implementation{Name: "cozystack-mcp", Version: version}, &mcp.ServerOptions{Instructions: ins})
	tools.Register(s, d)
	return s
}

// env returns the environment default of a flag (COZYSTACK_MCP_<NAME>), so one MCP client config can describe several
// clusters without repeating long argument lists.
func env(name, def string) string {
	if v := os.Getenv("COZYSTACK_MCP_" + name); v != "" {
		return v
	}
	return def
}

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, strings.Split(v, ",")...); return nil }

func main() {
	kubeconfig := flag.String("kubeconfig", env("KUBECONFIG", ""), "kubeconfig (default: KUBECONFIG / ~/.kube/config / in-cluster). In HTTP passthrough mode only its host and CA are used [COZYSTACK_MCP_KUBECONFIG]")
	kctx := flag.String("context", env("CONTEXT", ""), "kubeconfig context = which cluster and identity this instance uses (default: current-context) [COZYSTACK_MCP_CONTEXT]")
	ns := flag.String("namespace", env("NAMESPACE", ""), "default tenant namespace (default: the context's) [COZYSTACK_MCP_NAMESPACE]")
	clusterName := flag.String("cluster-name", env("CLUSTER_NAME", ""), "label of this cluster in instructions, plans and errors (default: the kubeconfig cluster name) [COZYSTACK_MCP_CLUSTER_NAME]")
	as := flag.String("as", "", "impersonate this user for every request (the kubeconfig identity needs the impersonate right); use it to run with fewer rights than the kubeconfig has")
	var asGroups list
	flag.Var(&asGroups, "as-group", "impersonated group, repeatable or comma-separated (needs --as), e.g. tenant-example-view")
	allowWrites := flag.Bool("allow-writes", false, "register write tools (create/patch/delete app, create_backup_job)")
	httpAddr := flag.String("http", "", "serve streamable HTTP on this address (e.g. 127.0.0.1:8090) instead of stdio")
	toolsets := flag.String("toolsets", "all", "comma-separated toolsets to expose: apps, inspect, backups, plan, write (write tools also need --allow-writes)")
	auth := flag.String("auth", "passthrough", "HTTP mode identity: passthrough (each request's Bearer token) or server (the kubeconfig's own identity; trusted single-user setups only)")
	silenceHint := flag.String("silence-hint", env("SILENCE_HINT", ""), "site command that silences DRBD alerts, shown in plans that create or delete replicated volumes (default: a generic amtool command) [COZYSTACK_MCP_SILENCE_HINT]")
	check := flag.Bool("check", false, "check the connection and identity, print the result as JSON and exit (0 = the Cozystack API answers)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("cozystack-mcp", version)
		return
	}
	sets, err := tools.ParseToolsets(*toolsets)
	if err != nil {
		log.Fatal(err)
	}
	if *silenceHint != "" {
		guard.SilenceHint = *silenceHint
	}
	opts := cozy.Options{Kubeconfig: *kubeconfig, Context: *kctx, Namespace: *ns, ClusterName: *clusterName, As: *as, AsGroups: asGroups}
	if *check {
		c, err := cozy.New(opts)
		if err != nil {
			log.Fatal(err)
		}
		info := c.Info(context.Background())
		b, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(b))
		if len(info.Problems) > 0 {
			os.Exit(1)
		}
		return
	}

	tokens := plan.NewTokens(10 * time.Minute)

	if *httpAddr == "" {
		c, err := cozy.New(opts)
		if err != nil {
			log.Fatal(err)
		}
		if err := newServer(&tools.Deps{Client: c, Tokens: tokens, AllowWrites: *allowWrites, Toolsets: sets}).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			log.Println(err)
			os.Exit(1)
		}
		return
	}

	var getServer func(*http.Request) *mcp.Server
	switch *auth {
	case "server":
		c, err := cozy.New(opts)
		if err != nil {
			log.Fatal(err)
		}
		s := newServer(&tools.Deps{Client: c, Tokens: tokens, AllowWrites: *allowWrites, Toolsets: sets})
		getServer = func(*http.Request) *mcp.Server { return s }
	case "passthrough":
		if *as != "" || len(asGroups) > 0 {
			log.Fatal("--as/--as-group cannot be combined with --auth=passthrough: each caller acts as itself")
		}
		base, ctxNS, id, err := cozy.BaseConfig(*kubeconfig, *kctx)
		if err != nil {
			log.Fatal(err)
		}
		id.ClusterName = *clusterName
		defNS := *ns
		if defNS == "" {
			defNS = ctxNS
		}
		getServer = func(r *http.Request) *mcp.Server {
			tok := bearer(r)
			c, err := cozy.ForToken(base, id, tok, defNS)
			if err != nil {
				log.Printf("client for caller: %v", err)
				return nil
			}
			return newServer(&tools.Deps{Client: c, Tokens: tokens, AllowWrites: *allowWrites, Toolsets: sets, CallerID: cozy.CallerID(tok)})
		}
	default:
		log.Fatalf("unknown --auth %q", *auth)
	}

	h := mcp.NewStreamableHTTPHandler(getServer, nil)
	var handler http.Handler = h
	if *auth == "passthrough" {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if bearer(r) == "" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="cozystack-mcp"`)
				http.Error(w, "a Bearer token accepted by the Kubernetes API is required", http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	log.Printf("cozystack-mcp %s on http://%s (auth=%s, writes=%v)", version, *httpAddr, *auth, *allowWrites)
	// Only the header read is bounded: MCP streams (SSE) stay open for as long as a session lasts.
	srv := &http.Server{Addr: *httpAddr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}
