package edgenode

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

var (
	errSignin  = errors.New("sign in with a new link")
	errAddress = errors.New("open this page at its configured address")
)

// commandLine is the actor recorded for commands run next to the relay's state.
const commandLine = "command line"

// operate runs one operator action. The command line and the console share it,
// so both follow the same rules and leave the same record.
func (r *Relay) operate(actor, action string, in AdminRequest) (any, error) {
	ttl := time.Duration(in.TTLSeconds) * time.Second
	done := map[string]bool{"ok": true}
	switch action {
	case "nodes":
		return r.Nodes(), nil
	case "activity":
		return r.activity.newest(200), nil
	case "invite":
		result, err := r.Invite(in.Node, ttl)
		if err == nil {
			r.record(byOperator, actor, "computer-invited", in.Node, "", "")
		}
		return result, err
	case "approve":
		grant, err := r.Approve(in.Node, in.Share, in.Target, in.Access, in.Port, ttl)
		if err == nil {
			r.record(byOperator, actor, "approved", in.Node, in.Share, grant.Target)
		}
		return grant, err
	case "withdraw":
		err := r.Withdraw(in.Node, in.Share)
		r.record(byOperator, actor, "withdrawn", in.Node, in.Share, "")
		return done, err
	case "revoke":
		err := r.Revoke(in.Node)
		r.record(byOperator, actor, "computer-removed", in.Node, "", "")
		return done, err
	case "block-account", "unblock-account":
		err := r.BlockAccount(in.Email, action == "block-account")
		if err == nil {
			r.record(byOperator, actor, map[bool]string{true: "account-blocked", false: "account-unblocked"}[action == "block-account"], "", "", in.Email)
		}
		return done, err
	case "allow-public", "disallow-public":
		err := r.AllowPublic(in.Node, action == "allow-public")
		if err == nil {
			r.record(byOperator, actor, map[bool]string{true: "public-allowed", false: "public-disallowed"}[action == "allow-public"], in.Node, "", "")
		}
		return done, err
	case "allow-network", "disallow-network":
		err := r.store.allowNetwork(in.Node, action == "allow-network")
		if err == nil {
			r.record(byOperator, actor, map[bool]string{true: "network-allowed", false: "network-disallowed"}[action == "allow-network"], in.Node, "", "")
		}
		return done, err
	case "pause", "resume":
		err := r.SetPaused(action == "pause")
		r.record(byOperator, actor, action+"d", "", "", "")
		return done, err
	case "invite-visitor":
		return r.InviteVisitor(actor, in.Node, in.Share, in.Name, in.Email)
	case "relink-visitor":
		return r.RelinkVisitor(actor, in.ID)
	case "remove-visitor":
		return done, r.RemoveVisitor(actor, in.ID)
	}
	return nil, fmt.Errorf("unknown action %q", action)
}

// Signin makes a one-time link to the console. Only the command line can call
// it: whoever may open the relay's state directory decides who is an operator.
func (r *Relay) Signin(name string) (map[string]any, error) {
	if r.config.ConsoleURL == "" {
		return nil, errors.New("the console is off; start the relay with --console")
	}
	name, err := validPersonName(name)
	if err != nil {
		return nil, err
	}
	secret, expires := r.operators.link(name)
	r.record(byOperator, name, "signin-link", "", "", "")
	return map[string]any{"name": name, "link": r.config.ConsoleURL + "/#" + secret, "expiresAt": expires.UTC().Truncate(time.Second)}, nil
}

type ConsoleState struct {
	Network  string       `json:"network"`
	Operator string       `json:"operator"`
	Now      time.Time    `json:"now"`
	Paused   bool         `json:"paused"`
	People   bool         `json:"people"` // whether named visitors can be invited
	Login    bool         `json:"login"`  // whether they can be invited by email
	Nodes    []NodeView   `json:"nodes"`
	Invites  []InviteView `json:"invites"`
}

func (r *Relay) ConsoleHandler() http.Handler {
	type handler = func(who string, request *http.Request, w http.ResponseWriter) (any, error)
	actions := map[string]handler{
		"state": func(who string, _ *http.Request, _ http.ResponseWriter) (any, error) {
			return ConsoleState{Network: r.config.TrustDomain, Operator: who, Now: r.config.now().UTC(), Paused: r.store.paused(),
				People: r.visitorSuffix != "", Login: r.login != nil, Nodes: r.Nodes(), Invites: r.store.openInvites()}, nil
		},
		"requests": func(_ string, request *http.Request, w http.ResponseWriter) (any, error) {
			var in AdminRequest
			if !readBody(w, request, &in) {
				return nil, errors.New("bad request")
			}
			return r.visits.requests(grantKey(in.Node, in.Share)), nil
		},
	}
	for _, name := range []string{"activity", "invite", "approve", "withdraw", "revoke", "block-account", "unblock-account", "allow-public", "disallow-public", "allow-network", "disallow-network", "pause", "resume", "invite-visitor", "relink-visitor", "remove-visitor"} {
		actions[name] = func(who string, request *http.Request, w http.ResponseWriter) (any, error) {
			var in AdminRequest
			if !readBody(w, request, &in) {
				return nil, errors.New("bad request")
			}
			return r.operate(who, name, in)
		}
	}
	return signedPages(r.config.ConsoleURL, r.operators, "console.html", []string{"app.css", "common.js", "console.js"}, actions)
}

func parseConsoleURL(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return "", err
	}
	local := parsed.Hostname() == "localhost" || net.ParseIP(parsed.Hostname()).IsLoopback()
	if parsed.Host == "" || (parsed.Path != "" && parsed.Path != "/") || (parsed.Scheme != "https" && (parsed.Scheme != "http" || !local)) {
		return "", errors.New("the console address must be https://HOST, or http://localhost:PORT on this computer")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// ServePages runs the console and the visitor gate, whichever are configured.
func (r *Relay) ServePages(ctx context.Context) error {
	failed := make(chan error, 2)
	servers := 0
	for _, item := range []struct {
		address string
		handler func() http.Handler
	}{{r.config.Console, r.ConsoleHandler}, {r.config.Visitors, r.GateHandler}} {
		if item.address == "" {
			continue
		}
		listener, err := net.Listen("tcp", item.address)
		if err != nil {
			return err
		}
		server := pageServer(item.handler())
		defer server.Close()
		servers++
		go func() { failed <- server.Serve(listener) }()
	}
	if servers == 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		return err
	}
}
