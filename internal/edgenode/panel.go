package edgenode

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// Panel is the owner's page for among-node. It listens on this computer only
// and edits the same files as the commands, so both can be used together.
type Panel struct {
	node   *Node
	origin string
	auth   *signins
	listen net.Listener
	life   context.Context

	mu      sync.Mutex
	running bool
	again   bool // connect once more after the stop in progress
	failure string
}

// PanelState adds what this process knows to the owner's view.
type PanelState struct {
	LocalView
	Failure string `json:"failure,omitempty"`
}

func NewPanel(ctx context.Context, node *Node) (*Panel, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return &Panel{node: node, origin: "http://localhost:" + port, auth: newSignins("pillars_panel", time.Now), listen: listener, life: ctx}, nil
}

// Link opens the panel once, for the person who ran the command.
func (p *Panel) Link() string {
	secret, _ := p.auth.link("owner")
	return p.origin + "/#" + secret
}

func (p *Panel) Serve() error {
	if _, err := p.node.membership(); err == nil && !p.node.stopped() {
		p.connect(false)
	}
	server := pageServer(p.handler())
	defer server.Close()
	stop := context.AfterFunc(p.life, func() { server.Close() })
	defer stop()
	if err := server.Serve(p.listen); p.life.Err() == nil {
		return err
	}
	for deadline := time.Now().Add(3 * time.Second); p.connected() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond) // let the connection say goodbye
	}
	return nil
}

func (p *Panel) connected() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.running }

// connect keeps the computer connected from this process, unless another
// among-node process already does. Asked while an earlier stop is still taking
// effect, it connects again afterwards.
func (p *Panel) connect(joined bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stopping := p.node.stopped()
	if p.running {
		p.again = stopping || joined // a new identity ends the old connection
		return
	}
	if view, err := p.node.View(); err == nil && view.Status.State == "connected" && !stopping {
		return
	}
	p.run()
}

// run is called with p.mu held.
func (p *Panel) run() {
	// Cleared here, so that stopped() from now on means a newer request to stop.
	_ = os.Remove(p.node.file("stopped.json"))
	p.running, p.again, p.failure = true, false, ""
	go func() {
		err := p.node.Run(p.life)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.running = false
		if err != nil {
			p.failure = err.Error()
		}
		if p.again && p.life.Err() == nil {
			p.run()
		}
	}()
}

func (p *Panel) stop() error {
	p.mu.Lock()
	p.again = false
	p.mu.Unlock()
	return p.node.Stop()
}

func (p *Panel) handler() http.Handler {
	type input struct {
		Code             string `json:"code"`
		Name             string `json:"name"`
		Target           string `json:"target"`
		AllowLAN         bool   `json:"allowLan"`
		ConfirmSensitive bool   `json:"confirmSensitive"`
	}
	state := func() (any, error) {
		view, err := p.node.View()
		p.mu.Lock()
		defer p.mu.Unlock()
		return PanelState{LocalView: view, Failure: p.failure}, err
	}
	do := func(action func(context.Context, input) error) func(string, *http.Request, http.ResponseWriter) (any, error) {
		return func(_ string, request *http.Request, w http.ResponseWriter) (any, error) {
			var in input
			if !readBody(w, request, &in) {
				return nil, errors.New("bad request")
			}
			if err := action(request.Context(), in); err != nil {
				return nil, err
			}
			return state()
		}
	}
	return signedPages(p.origin, p.auth, "panel.html", []string{"app.css", "common.js", "panel.js"}, map[string]func(string, *http.Request, http.ResponseWriter) (any, error){
		"state": func(string, *http.Request, http.ResponseWriter) (any, error) { return state() },
		"join": do(func(ctx context.Context, in input) error {
			if _, err := p.node.Join(ctx, in.Code); err != nil {
				return err
			}
			p.connect(true)
			return nil
		}),
		"share": do(func(_ context.Context, in input) error {
			_, err := p.node.Share(in.Name, in.Target, in.AllowLAN, in.ConfirmSensitive)
			return err
		}),
		"unshare": do(func(_ context.Context, in input) error { return p.node.Unshare(in.Name) }),
		"start":   do(func(context.Context, input) error { p.connect(false); return nil }),
		"stop":    do(func(context.Context, input) error { return p.stop() }),
		"leave":   do(func(context.Context, input) error { return p.node.Leave() }),
	})
}
