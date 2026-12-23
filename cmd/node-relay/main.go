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
	if action == "serve" {
		return serve(ctx, flags, state, args[1:])
	}
	required := map[string][]string{"invite": {"node"}, "nodes": {}, "approve": {"node", "share", "target"}, "withdraw": {"node", "share"}, "revoke": {"node"}}
	needs, known := required[action]
	if !known {
		return fmt.Errorf("unknown command %q; run node-relay help", action)
	}
	var input edgenode.AdminRequest
	flags.StringVar(&input.Node, "node", "", "computer name")
	flags.StringVar(&input.Share, "share", "", "service name")
	flags.StringVar(&input.Target, "target", "", "the target you reviewed in the nodes output")
	flags.IntVar(&input.Port, "port", 0, "port to open; 0 chooses a free one")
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
	flags.Var(&endpoints, "public-endpoint", "HOST:PORT computers dial; repeat for alternatives")
	trust := flags.String("trust-domain", "", "permanent name of this network")
	listen := flags.String("listen", ":8444", "UDP address to accept computers on")
	publishHost := flags.String("publish-host", "127.0.0.1", "address approved services listen on")
	from := flags.Int("publish-from", 20000, "first port for approved services")
	to := flags.Int("publish-to", 20099, "last port for approved services")
	if err := flags.Parse(args); err != nil {
		return err
	}
	relay, err := edgenode.NewRelay(edgenode.RelayConfig{Directory: *state, TrustDomain: *trust, Listen: *listen, Endpoints: endpoints,
		PublishHost: *publishHost, PublishFrom: *from, PublishTo: *to, Log: slog.New(slog.NewJSONHandler(os.Stdout, nil))})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		if err := relay.ServeAdmin(ctx); err != nil {
			cancel(err)
		}
	}()
	err = relay.Serve(ctx)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}
