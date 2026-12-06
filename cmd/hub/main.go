package main

import (
	"context"
	"crypto/tls"
	"github.com/re8ch/among-clusters/internal/producttls"
	"github.com/re8ch/among-clusters/internal/telemetry"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/re8ch/among-clusters/internal/api"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func main() {
	diagnostics := telemetry.NewFromEnv("among-hub")
	cfg, err := rest.InClusterConfig()
	if err != nil {
		log.Fatal(err)
	}
	cfg.Wrap(func(base http.RoundTripper) http.RoundTripper {
		return telemetry.Transport(base, "local_kubernetes", "")
	})
	foreground, err := kubernetesBudget(cfg, "HUB_KUBE", 40, 80)
	if err != nil {
		log.Fatal(err)
	}
	background, err := kubernetesBudget(cfg, "HUB_RECONCILE_KUBE", 10, 20)
	if err != nil {
		log.Fatal(err)
	}
	client, err := dynamic.NewForConfig(foreground)
	if err != nil {
		log.Fatal(err)
	}
	address := os.Getenv("LISTEN_ADDRESS")
	if address == "" {
		address = ":8080"
	}
	core, err := kubernetes.NewForConfig(foreground)
	if err != nil {
		log.Fatal(err)
	}
	server := &api.SovereignServer{Store: &api.KubernetesSovereignStore{Dynamic: client, Core: core}, AdminToken: os.Getenv("ADMIN_TOKEN")}
	interval := 60 * time.Second
	if value := os.Getenv("RECONCILE_INTERVAL"); value != "" {
		if parsed, parseErr := time.ParseDuration(value); parseErr == nil && parsed >= 15*time.Second {
			interval = parsed
		}
	}
	reconcileClient, err := dynamic.NewForConfig(background)
	if err != nil {
		log.Fatal(err)
	}
	reconcileCore, err := kubernetes.NewForConfig(background)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Kubernetes control budget qps=%g burst=%d; reconciliation qps=%g burst=%d", foreground.QPS, foreground.Burst, background.QPS, background.Burst)
	go (&api.SovereignReconciler{Client: reconcileClient, Core: reconcileCore, ManagedAccessEnabled: api.ManagedAccessFromEnv(), Interval: interval}).Run(context.Background())
	log.Printf("AmongClusters hub listening on %s", address)
	go diagnostics.ServeMetrics()
	httpServer := &http.Server{Addr: address, Handler: diagnostics.Handler(server.Handler()), ReadHeaderTimeout: 10 * time.Second}
	certFile, keyFile := os.Getenv("HUB_TLS_CERT_FILE"), os.Getenv("HUB_TLS_KEY_FILE")
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			log.Fatal("both HUB_TLS_CERT_FILE and HUB_TLS_KEY_FILE are required")
		}
		config, err := producttls.ServerConfig(certFile, keyFile)
		if err != nil {
			log.Fatal(err)
		}
		listener, err := tls.Listen("tcp", address, config)
		if err != nil {
			log.Fatal(err)
		}
		log.Fatal(httpServer.Serve(listener))
	}
	log.Fatal(httpServer.ListenAndServe())
}
