package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/re8ch/among-clusters/internal/identity"
)

func fixtureIdentity(t *testing.T, id string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	material, err := identity.Generate(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(material.CertificatePEM, material.PrivateKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(material.BundlePEM) {
		t.Fatal("missing test CA")
	}
	return cert, roots
}

func consumerPort(t *testing.T, registry *sessionRegistry, peer, service string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ctx := t.Context()
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.SetDeadline(time.Now().Add(5 * time.Second))
			proxyImport(ctx, c, tls.Certificate{}, nil, registry, importRoute{ExpectedSPIFFEID: peer, ServiceIdentity: service, SessionOnly: true})
		}
	}()
	return l.Addr().String()
}

// Unary Health.Check for the empty service and its framed SERVING response.
const healthPath = "/grpc.health.v1.Health/Check"
const healthRequest = "\x00\x00\x00\x00\x00"
const serving = "\x00\x00\x00\x00\x02\x08\x01"

func consumerExports(t *testing.T, site string) (map[string]exportRoute, *http.Client) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath {
			b, err := io.ReadAll(r.Body)
			if err != nil || r.Method != "POST" || r.ProtoMajor != 2 || r.Header.Get("Content-Type") != "application/grpc" || string(b) != healthRequest {
				w.WriteHeader(400)
				return
			}
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Set("Trailer", "Grpc-Status")
			io.WriteString(w, serving)
			w.Header().Set("Grpc-Status", "0")
			return
		}
		io.WriteString(w, site+r.URL.Path)
	})
	plain := httptest.NewServer(handler)
	secure := httptest.NewUnstartedServer(handler)
	secure.EnableHTTP2 = true
	secure.StartTLS()
	t.Cleanup(plain.Close)
	t.Cleanup(secure.Close)
	routes := map[string]exportRoute{}
	for name, server := range map[string]*httptest.Server{"http": plain, "https": secure, "grpc": secure, "denied": plain} {
		peer := "allowed"
		if name == "denied" {
			peer = "other"
		}
		routes[name] = exportRoute{ServiceIdentity: name, Target: server.Listener.Addr().String(), TargetPeers: []string{peer}}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		if body, err := io.ReadAll(c); err == nil {
			io.WriteString(c, site+string(body))
		}
	}()
	routes["tcp"] = exportRoute{ServiceIdentity: "tcp", Target: listener.Addr().String(), TargetPeers: []string{"allowed"}}
	client := secure.Client()
	client.Timeout = 4 * time.Second
	return routes, client
}

func TestBidirectionalConsumers(t *testing.T) {
	for _, key := range []string{"TLS_CERT_FILE", "TLS_KEY_FILE", "EXPORTS_FILE"} {
		t.Setenv(key, t.TempDir()+"/absent")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const a, b = "spiffe://a.test/gateway", "spiffe://b.test/gateway"
	ac, ar := fixtureIdentity(t, a)
	bc, br := fixtureIdentity(t, b)
	l, err := quic.ListenAddr("127.0.0.1:0", tlsConfig(bc, ar, "", true), sessionQUICConfig(false))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	outbound, err := quic.DialAddr(ctx, l.Addr().String(), tlsConfig(ac, br, b, false), sessionQUICConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	defer outbound.CloseWithError(0, "done")
	inbound, err := l.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	registries := map[string]*sessionRegistry{}
	clients := map[string]*http.Client{}
	for _, side := range []struct {
		id, peer string
		conn     *quic.Conn
	}{{a, b, outbound}, {b, a, inbound}} {
		peer := side.conn.ConnectionState().TLS.PeerCertificates[0].URIs[0].String()
		if peer != side.peer {
			t.Fatalf("wrong peer %s", peer)
		}
		routes, client := consumerExports(t, side.id)
		registry := newSessionRegistry()
		go handleConnection(ctx, side.conn, peer, routes, map[string][]string{"allowed": {peer}}, registry, false)
		if registry.wait(ctx, peer, time.Second) == nil {
			t.Fatal("no session")
		}
		registries[side.id] = registry
		clients[side.id] = client
	}
	for from, to := range map[string]string{a: b, b: a} {
		for _, service := range []string{"tcp", "http", "https", "grpc", "denied"} {
			t.Run(from+"/"+service, func(t *testing.T) {
				addr := consumerPort(t, registries[from], to, service)
				if service == "denied" || service == "tcp" {
					conn, err := net.DialTimeout("tcp", addr, time.Second)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(3 * time.Second))
					if service == "tcp" {
						if _, err := io.WriteString(conn, "\x00"+from); err != nil {
							t.Fatal(err)
						}
						if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
							t.Fatal(err)
						}
						data, err := io.ReadAll(conn)
						if err != nil || string(data) != to+"\x00"+from {
							t.Fatalf("tcp receipt %q %v", data, err)
						}
						return
					}
					if _, err := io.WriteString(conn, "GET / HTTP/1.0\r\n\r\n"); err != nil {
						t.Fatal(err)
					}
					if n, err := conn.Read(make([]byte, 1)); n != 0 || err != io.EOF {
						t.Fatalf("expected denied stream EOF, got %d %v", n, err)
					}
					return
				}
				if service == "grpc" {
					req, err := http.NewRequest("POST", "https://"+addr+healthPath, strings.NewReader(healthRequest))
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Content-Type", "application/grpc")
					req.Header.Set("Te", "trailers")
					res, err := clients[to].Do(req)
					if err != nil {
						t.Fatal(err)
					}
					defer res.Body.Close()
					data, err := io.ReadAll(res.Body)
					if err != nil || res.ProtoMajor != 2 || res.StatusCode != 200 || res.Trailer.Get("Grpc-Status") != "0" || string(data) != serving {
						t.Fatalf("grpc receipt %q %v", data, err)
					}
					return
				}
				path := "/" + strings.TrimPrefix(from, "spiffe://")
				res, err := clients[to].Get(service + "://" + addr + path)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				data, err := io.ReadAll(res.Body)
				if err != nil || res.StatusCode != 200 || string(data) != to+path {
					t.Fatalf("wrong receipt %q %v", data, err)
				}
				if service == "https" && (res.TLS == nil || res.ProtoMajor != 2) {
					t.Fatal("expected TLS HTTP/2")
				}
			})
		}
	}
}
