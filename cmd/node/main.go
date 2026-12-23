// Command among-node connects this computer to a network and shares only the
// local services its owner names. Every command prints JSON.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

const usage = `among-node connects this computer to a network, sharing only what you name.

  among-node join CODE            use an invitation code ("-" reads it from standard input)
  among-node up                   stay connected until stopped (keep this running)
  among-node share NAME TARGET    offer a local service, for example: share web 3000
       --allow-lan                TARGET is another device on your local network
       --confirm-sensitive        TARGET is a remote-control service such as SSH
  among-node unshare NAME         stop offering it and drop its connections
  among-node status               show connection, shares and approvals
  among-node stop                 disconnect; shares are kept for the next "up"
  among-node leave                disconnect and delete this computer's key and shares
  among-node version

Nothing is reachable until the network operator also approves a share.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"error": err.Error()})
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("a command is required")
	}
	directory, err := edgenode.DefaultNodeDirectory()
	if err != nil {
		return err
	}
	node := edgenode.OpenNode(directory)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	command, args := args[0], args[1:]
	want := map[string]int{"join": 1, "share": 2, "unshare": 1}[command]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	allowLAN, confirmSensitive := new(bool), new(bool)
	if command == "share" {
		flags.BoolVar(allowLAN, "allow-lan", false, "the target is another device on the local network")
		flags.BoolVar(confirmSensitive, "confirm-sensitive", false, "the owner explicitly wants to share a remote-control service")
	}
	// Flags may come before, between or after the values.
	var values []string
	for rest := args; ; {
		if err = flags.Parse(rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		values, rest = append(values, rest[0]), rest[1:]
		if len(rest) == 0 {
			break
		}
	}
	if len(values) != want {
		return fmt.Errorf("%s needs %d value(s), got %d; run among-node help", command, want, len(values))
	}
	switch command {
	case "join":
		code := values[0]
		if code == "-" {
			if code, err = bufio.NewReader(os.Stdin).ReadString('\n'); err != nil && code == "" {
				return err
			}
		}
		name, err := node.Join(ctx, code)
		if err != nil {
			return err
		}
		return output(map[string]any{"joined": true, "node": name, "next": "run among-node up and keep it running; nothing is shared yet"})
	case "up":
		node.Log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
		return node.Run(ctx)
	case "share":
		share, err := node.Share(values[0], values[1], *allowLAN, *confirmSensitive)
		if err != nil {
			return err
		}
		return output(map[string]any{"share": share, "next": "the network operator must approve it before anyone can connect"})
	case "unshare":
		err = node.Unshare(values[0])
	case "stop":
		err = node.Stop()
	case "leave":
		err = node.Leave()
	case "status":
		view, err := node.View()
		if err != nil {
			return err
		}
		return output(view)
	case "version", "--version":
		return output(map[string]string{"version": edgenode.Version})
	case "help", "--help", "-h":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q; run among-node help", command)
	}
	if err != nil {
		return err
	}
	return output(map[string]bool{"ok": true})
}

func output(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
