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
	"time"

	"github.com/re8ch/among-clusters/internal/edgenode"
)

const usage = `among-node connects this computer to a network, sharing only what you name.

  among-node login                sign in with an account in the browser to connect
       --network URL              another network than the public one of Pillars
  among-node join CODE            use an invitation code ("-" reads it from standard input)
  among-node up                   stay connected until stopped (keep this running)
  among-node panel                open a page to join, share, see who is watching and stop
       --no-browser               print the page's one-time link instead of opening it
  among-node app                  for a desktop app: takes requests as lines of JSON on
                                  standard input and ends when that closes
  among-node share NAME TARGET    offer a local service, for example: share web 3000
       --allow-lan                TARGET is another device on your local network
       --confirm-sensitive        TARGET is a remote-control service such as SSH
  among-node unshare NAME         stop offering it and drop its connections
  among-node link NAME            connected by login: a personal link to a shared web
                                  page for one more person, valid for up to a week
  among-node unlink NAME          take back every link to it
  among-node publish NAME         let anyone open a shared web page, if the network
                                  operator allows this computer to
       --for 24h                  how long, up to 7 days
  among-node unpublish NAME       close it again; personal links stay
  among-node clusters             name the Kubernetes clusters in your kubeconfig
  among-node cluster NAME         read network evidence, cluster trust and public
                                  entrances of Pillars products there; changes nothing
  among-node status               show connection, shares and approvals
  among-node stop                 disconnect; shares are kept for the next "up"
  among-node leave                disconnect and delete this computer's key and shares
  among-node version

Nothing is reachable until the network operator also approves a share. On a computer
connected by login, you open web pages to people yourself with link.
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
	want := map[string]int{"join": 1, "share": 2, "unshare": 1, "link": 1, "unlink": 1, "publish": 1, "unpublish": 1, "cluster": 1}[command]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	allowLAN, confirmSensitive := new(bool), new(bool)
	if command == "share" {
		flags.BoolVar(allowLAN, "allow-lan", false, "the target is another device on the local network")
		flags.BoolVar(confirmSensitive, "confirm-sensitive", false, "the owner explicitly wants to share a remote-control service")
	}
	network := new(string)
	if command == "login" {
		flags.StringVar(network, "network", "", "sign-in address of the network, such as https://login.share.example.com")
	}
	publicFor := new(time.Duration)
	if command == "publish" {
		flags.DurationVar(publicFor, "for", 24*time.Hour, "how long anyone can open it")
	}
	noBrowser := new(bool)
	if command == "panel" {
		flags.BoolVar(noBrowser, "no-browser", false, "print the link instead of opening a browser")
	}
	// Flags may come before, between or after the values.
	var values []string
	for rest := args; ; {
		if err = flags.Parse(rest); errors.Is(err, flag.ErrHelp) {
			return nil // the flags were printed
		} else if err != nil {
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
	case "login":
		name, account, err := node.SignIn(ctx, *network, func(link string) error {
			fmt.Fprintln(os.Stderr, "Sign in with your browser. If it does not open, use this address on this computer:\n"+link)
			_ = edgenode.OpenBrowser(link)
			return nil
		})
		if err != nil {
			return err
		}
		return output(map[string]any{"joined": true, "node": name, "account": account, "next": "run among-node up and keep it running; nothing is shared yet"})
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
	case "app":
		node.Log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
		return edgenode.ServeApp(ctx, node, os.Stdin, os.Stdout)
	case "panel":
		node.Log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
		panel, err := edgenode.NewPanel(ctx, node)
		if err != nil {
			return err
		}
		link := panel.Link()
		if *noBrowser || edgenode.OpenBrowser(link) != nil {
			if err = output(map[string]string{"open": link, "next": "open this link on this computer within 10 minutes; it works once"}); err != nil {
				return err
			}
		}
		return panel.Serve()
	case "share":
		share, err := node.Share(values[0], values[1], *allowLAN, *confirmSensitive)
		if err != nil {
			return err
		}
		next := "the network operator must approve it before anyone can connect"
		if view, viewErr := node.View(); viewErr == nil && view.Account != "" {
			next = "nobody can open it yet; run among-node link " + share.Name + " for each person who may"
		}
		return output(map[string]any{"share": share, "next": next})
	case "link":
		link, err := node.Link(ctx, values[0])
		if err != nil {
			return err
		}
		return output(link)
	case "publish":
		public, err := node.Publish(ctx, values[0], *publicFor)
		if err != nil {
			return err
		}
		return output(public)
	case "clusters":
		names, err := edgenode.ClusterContexts(ctx)
		if err != nil {
			return err
		}
		return output(map[string]any{"clusters": names})
	case "cluster":
		view, err := edgenode.LookAtCluster(ctx, values[0])
		if err != nil {
			return err
		}
		return output(view)
	case "unpublish":
		err = node.Unpublish(ctx, values[0])
	case "unshare":
		err = node.Unshare(values[0])
	case "unlink":
		err = node.Unlink(ctx, values[0])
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
