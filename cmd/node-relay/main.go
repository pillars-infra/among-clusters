// Command node-relay is the network side of edge nodes: it accepts invited
// computers and opens a port for each service the operator approves.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

const usage = `node-relay lets invited computers offer approved services to this network.

  node-relay serve --trust-domain NAME --public-endpoint HOST:PORT [options]
  node-relay invite --node NAME [--for 24h]
  node-relay nodes
  node-relay approve --node NAME --share NAME --target IP:PORT [--for 24h] [--port N]
  node-relay withdraw --node NAME --share NAME
  node-relay revoke --node NAME
  node-relay block-account --email ADDRESS     remove an account's computers, keep it out
  node-relay unblock-account --email ADDRESS
  node-relay allow-public --node NAME   let its owner open web pages to everyone
  node-relay disallow-public --node NAME
  node-relay allow-network --node NAME  let it see path checks, cluster trust and
                                        public entrances; needs --network-file
  node-relay disallow-network --node NAME
  node-relay pause | resume             close every share at once, or open them again
  node-relay activity                   who did what, newest first

Web pages, when serve runs with --console and --visitors:
  node-relay signin --name PERSON       one-time link to the operator console
  node-relay approve --access people --node NAME --share NAME --target IP:PORT
  node-relay invite-visitor --node NAME --share NAME --name PERSON [--email ADDRESS]
  node-relay relink-visitor --id ID     replace a link, for example for a new phone
  node-relay remove-visitor --id ID

  node-relay watch --configmap NAME     in a pod of its own: keep the summary for
                                        --network-file in this ConfigMap

serve posts requests and ending approvals to the Slack-compatible webhook in the
environment variable NODE_RELAY_NOTIFY_URL, if it is set.

All commands use --state (default /var/lib/node-relay). Results are JSON.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(os.Stderr, usage)
		return nil
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	action := args[0]
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	state := flags.String("state", "/var/lib/node-relay", "private directory for relay state")
	if action == "watch" {
		configMap := flags.String("configmap", "", "existing ConfigMap in this namespace to keep the summary in")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *configMap == "" {
			return errors.New("watch needs --configmap")
		}
		watcher, err := edgenode.NewWatcher()
		if err != nil {
			return err
		}
		return watcher.Run(ctx, *configMap, slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	}
	if action == "serve" {
		return serve(ctx, flags, state, args[1:])
	}
	required := map[string][]string{"invite": {"node"}, "nodes": {}, "approve": {"node", "share", "target"}, "withdraw": {"node", "share"}, "revoke": {"node"}, "block-account": {"email"}, "unblock-account": {"email"}, "allow-public": {"node"}, "disallow-public": {"node"}, "allow-network": {"node"}, "disallow-network": {"node"},
		"pause": {}, "resume": {}, "activity": {}, "signin": {"name"},
		"invite-visitor": {"node", "share", "name"}, "relink-visitor": {"id"}, "remove-visitor": {"id"}}
	needs, known := required[action]
	if !known {
		return fmt.Errorf("unknown command %q; run node-relay help", action)
	}
	var input edgenode.AdminRequest
	flags.StringVar(&input.Node, "node", "", "computer name")
	flags.StringVar(&input.Share, "share", "", "service name")
	flags.StringVar(&input.Target, "target", "", "the target you reviewed in the nodes output")
	flags.IntVar(&input.Port, "port", 0, "port to open; 0 chooses a free one")
	flags.StringVar(&input.Access, "access", "", "network (a port without a login) or people (a web page for named visitors)")
	flags.StringVar(&input.Name, "name", "", "a person's name")
	flags.StringVar(&input.Email, "email", "", "the person signs in with this address instead of a personal link")
	flags.StringVar(&input.ID, "id", "", "visitor ID from the nodes output")
	ttl := flags.Duration("for", 24*time.Hour, "how long this stays valid")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected value %q", flags.Arg(0))
	}
	for _, name := range needs {
		if flags.Lookup(name).Value.String() == "" {
			return fmt.Errorf("%s needs --%s", action, name)
		}
	}
	input.TTLSeconds = int64(*ttl / time.Second)
	result, err := edgenode.CallAdmin(ctx, *state, action, input)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

type list []string

func (l *list) String() string         { return strings.Join(*l, ",") }
func (l *list) Set(value string) error { *l = append(*l, value); return nil }

func serve(ctx context.Context, flags *flag.FlagSet, state *string, args []string) error {
	var endpoints list
	flags.Var(&endpoints, "public-endpoint", "HOST:PORT computers dial, or https://HOST/PATH that leads to --fallback; repeat for alternatives")
	trust := flags.String("trust-domain", "", "permanent name of this network")
	listen := flags.String("listen", ":8444", "UDP address to accept computers on")
	fallback := flags.String("fallback", "", "TCP address for computers whose network blocks UDP, such as 127.0.0.1:8448; empty is off")
	issuer := flags.String("login-issuer", "", "OpenID Connect provider for visitors invited by email; empty is off")
	clientID := flags.String("login-client-id", "", "client ID at that provider; its secret comes from NODE_RELAY_LOGIN_SECRET")
	backupIssuer := flags.String("login-backup-issuer", "", "second provider, used while the first does not answer; empty is off")
	backupClientID := flags.String("login-backup-client-id", "", "client ID at the second provider; its secret comes from NODE_RELAY_LOGIN_BACKUP_SECRET")
	accountComputers := flags.Int("account-computers", 0, "computers anyone who signs in at --login-issuer may connect without an invitation; 0 is off")
	var sites list
	flags.Var(&sites, "site", "page of a website where those people may see their computers too, such as https://pilrs.org/my/; repeat for more")
	notifyLanguage := flags.String("notify-language", "en", "language of notifications: en or zh")
	publishHost := flags.String("publish-host", "127.0.0.1", "address approved services listen on")
	from := flags.Int("publish-from", 20000, "first port for approved services")
	to := flags.Int("publish-to", 20099, "last port for approved services")
	console := flags.String("console", "", "address for the operator console, such as 127.0.0.1:8445; empty is off")
	consoleURL := flags.String("console-url", "http://localhost:8445", "address operators open; https unless it is on this computer")
	visitors := flags.String("visitors", "", "address for pages shared with named people, such as 127.0.0.1:8447; empty is off")
	visitorsURL := flags.String("visitors-url", "http://*.localhost:8447", "address visitors open, with * for the page; https unless it is on this computer")
	networkFile := flags.String("network-file", "", "summary kept by node-relay watch, shown to computers after allow-network; empty is off")
	if err := flags.Parse(args); err != nil {
		return err
	}
	relay, err := edgenode.NewRelay(edgenode.RelayConfig{Directory: *state, TrustDomain: *trust, Listen: *listen, Endpoints: endpoints, Fallback: *fallback,
		Login:            edgenode.LoginConfig{Issuer: *issuer, ClientID: *clientID, ClientSecret: os.Getenv("NODE_RELAY_LOGIN_SECRET")},
		LoginBackup:      edgenode.LoginConfig{Issuer: *backupIssuer, ClientID: *backupClientID, ClientSecret: os.Getenv("NODE_RELAY_LOGIN_BACKUP_SECRET")},
		AccountComputers: *accountComputers, Sites: sites, NetworkFile: *networkFile,
		NotifyURL: os.Getenv("NODE_RELAY_NOTIFY_URL"), NotifyLanguage: *notifyLanguage,
		PublishHost: *publishHost, PublishFrom: *from, PublishTo: *to,
		Console: *console, ConsoleURL: *consoleURL, Visitors: *visitors, VisitorsURL: *visitorsURL, Log: slog.New(slog.NewJSONHandler(os.Stdout, nil))})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	for _, part := range []func(context.Context) error{relay.ServeAdmin, relay.ServePages} {
		go func() {
			if err := part(ctx); err != nil {
				cancel(err)
			}
		}()
	}
	err = relay.Serve(ctx)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}
