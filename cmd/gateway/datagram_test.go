package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"

	"github.com/re8ch/among-clusters/internal/model"
	"net"

	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/re8ch/among-clusters/internal/identity"
)

func udpFixtureIdentity(t *testing.T, id string) (tls.Certificate, *x509.CertPool) {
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

func TestBidirectionalDatagrams(t *testing.T) {
	for _, key := range []string{"TLS_CERT_FILE", "TLS_KEY_FILE", "EXPORTS_FILE"} {
		t.Setenv(key, t.TempDir()+"/absent")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const a, b = "spiffe://a.test/gateway", "spiffe://b.test/gateway"
	ac, ar := udpFixtureIdentity(t, a)
	bc, br := udpFixtureIdentity(t, b)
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
	routesFile := t.TempDir() + "/routes.json"
	t.Setenv("EXPORTS_FILE", routesFile)
	var routes []exportRoute
	for _, side := range []struct {
		id, peer string
		conn     *quic.Conn
	}{{a, b, outbound}, {b, a, inbound}} {
		peer := side.conn.ConnectionState().TLS.PeerCertificates[0].URIs[0].String()
		if peer != side.peer {
			t.Fatal("invalid peer")
		}
		registry := newSessionRegistry()
		registries[side.id] = registry
		go handleConnection(ctx, side.conn, peer, nil, map[string][]string{"allowed": {peer}}, registry, false)
		if registry.wait(ctx, peer, time.Second) == nil {
			t.Fatal("session missing")
		}
		backend, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer backend.Close()
		go func() {
			buf := make([]byte, 128)
			for {
				n, addr, err := backend.ReadFrom(buf)
				if err != nil {
					return
				}
				backend.WriteTo(append([]byte(side.id), buf[:n]...), addr)
			}
		}()
		routes = append(routes, exportRoute{ServiceIdentity: model.UDPRoutePrefix + side.id + "/echo", UDPTarget: backend.LocalAddr().String(), TargetPeers: []string{"allowed"}, LeaseRequired: true, AcceptedGeneration: 1, ExpiresAt: time.Now().Add(time.Minute).Format(time.RFC3339Nano)})
	}
	putExportRoutes(t, routesFile, routes)
	for from, to := range map[string]string{a: b, b: a} {
		l, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go serveDatagrams(ctx, l, registries[from], importRoute{Protocol: "udp", ServiceIdentity: to + "/echo", ExpectedSPIFFEID: to, SessionOnly: true})
		c, err := net.Dial("udp", l.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, msg := range []string{"first", "\x00second"} {
			c.SetDeadline(time.Now().Add(3 * time.Second))
			if _, err := c.Write([]byte(msg)); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 128)
			n, err := c.Read(buf)
			if err != nil || string(buf[:n]) != to+msg {
				t.Fatalf("unexpected UDP receipt %q %v", buf[:n], err)
			}
		}
		t.Logf("%s to %s: two correlated UDP replies", from, to)
		for i := range routes {
			if routes[i].ServiceIdentity == model.UDPRoutePrefix+to+"/echo" {
				routes[i].Revoked = true
			}
		}
		putExportRoutes(t, routesFile, routes)
		c.SetDeadline(time.Now().Add(250 * time.Millisecond))
		if _, err := c.Write([]byte("revoked")); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Read(make([]byte, 128)); err == nil {
			t.Fatal("revoked UDP route accepted")
		}
	}
}

func TestDatagramLease(t *testing.T) {
	now := time.Now()
	route := exportRoute{ServiceIdentity: model.UDPRoutePrefix + "spiffe://a.test/svc", UDPTarget: "127.0.0.1:1234", TargetPeers: []string{"peer"}, LeaseRequired: true, AcceptedGeneration: 1, ExpiresAt: now.Add(time.Minute).Format(time.RFC3339Nano)}
	if !exportUsable(route, now) || exportUsable(route, now.Add(time.Minute)) {
		t.Fatal("lease deadline")
	}
	for _, change := range []func(*exportRoute){
		func(r *exportRoute) { r.Target = r.UDPTarget },
		func(r *exportRoute) { r.ServiceIdentity = "spiffe://a.test/svc" },
		func(r *exportRoute) { r.LeaseRequired = false },
		func(r *exportRoute) { r.TargetPeers = []string{"*"} },
		func(r *exportRoute) { r.AcceptedGeneration = 0 },
	} {
		invalid := route
		change(&invalid)
		if exportUsable(invalid, now) {
			t.Fatal("invalid lease accepted")
		}
	}
}
