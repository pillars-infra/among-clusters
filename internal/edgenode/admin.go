package edgenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The operator interface is a private Unix socket next to the relay state, so
// whoever may open that directory is the operator and nothing listens publicly.
const adminSocket = "admin.sock"

type AdminRequest struct {
	Node       string `json:"node,omitempty"`
	Share      string `json:"share,omitempty"`
	Target     string `json:"target,omitempty"`
	Port       int    `json:"port,omitempty"`
	TTLSeconds int64  `json:"ttlSeconds,omitempty"`
}

func (r *Relay) ServeAdmin(ctx context.Context) error {
	path := filepath.Join(r.config.Directory, adminSocket)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return err
	}
	server := &http.Server{Handler: r.adminHandler(), ReadHeaderTimeout: 5 * time.Second}
	context.AfterFunc(ctx, func() { server.Close() })
	if err = server.Serve(listener); ctx.Err() != nil {
		return nil
	}
	return err
}

func (r *Relay) adminHandler() http.Handler {
	mux := http.NewServeMux()
	handle := func(name string, action func(AdminRequest) (any, error)) {
		mux.HandleFunc("POST /"+name, func(w http.ResponseWriter, request *http.Request) {
			var input AdminRequest
			var result any
			err := readMessage(request.Body, &input)
			if err == nil {
				result, err = action(input)
			}
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				result = map[string]string{"error": err.Error()}
			}
			_ = writeMessage(w, result)
		})
	}
	done := map[string]bool{"ok": true}
	seconds := func(input AdminRequest) time.Duration { return time.Duration(input.TTLSeconds) * time.Second }
	handle("nodes", func(AdminRequest) (any, error) { return r.Nodes(), nil })
	handle("invite", func(in AdminRequest) (any, error) { return r.Invite(in.Node, seconds(in)) })
	handle("approve", func(in AdminRequest) (any, error) {
		return r.Approve(in.Node, in.Share, in.Target, in.Port, seconds(in))
	})
	handle("withdraw", func(in AdminRequest) (any, error) { return done, r.Withdraw(in.Node, in.Share) })
	handle("revoke", func(in AdminRequest) (any, error) { return done, r.Revoke(in.Node) })
	return mux
}

// CallAdmin runs one operator action against the relay using directory.
func CallAdmin(ctx context.Context, directory, action string, input AdminRequest) (json.RawMessage, error) {
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(directory, adminSocket))
	}}}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://relay/"+action, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("the relay is not running with this directory: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		var failure struct{ Error string }
		if json.Unmarshal(body, &failure) != nil || failure.Error == "" {
			failure.Error = response.Status
		}
		return nil, errors.New(failure.Error)
	}
	return body, nil
}
