package main

import (
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/dagweave/connector/engine"
	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// connectorModule is the module the embedded connector is built from.
const connectorModule = "github.com/dagweave/connector"

// startEmbeddedConnector runs the connector inside this process when
// CONNECTOR_EMBEDDED is true, so an install on one cluster has no connector
// Deployment and nothing enrolling through the ingress. The connector dials this
// server on loopback. The chart runs the pod as the connector's ServiceAccount with
// the connector's selector labels, so the connector's RBAC and Services apply unchanged.
func startEmbeddedConnector(addr string) {
	if !boolEnv("CONNECTOR_EMBEDDED") {
		return
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		log.Fatalf("CONNECTOR_EMBEDDED: cannot read a port from ADDR %q: %v", addr, err)
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		log.Fatalf("CONNECTOR_EMBEDDED needs the Kubernetes API: %v", err)
	}
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))

	// HTTP/2 without TLS, which the h2c wrapper on this server speaks, so the long-lived
	// command stream and status stream share one connection.
	tr := &http.Transport{Protocols: new(http.Protocols)}
	tr.Protocols.SetUnencryptedHTTP2(true)

	o := engine.Options{
		Endpoint:              "http://127.0.0.1:" + port,
		HTTPClient:            &http.Client{Transport: tr},
		Namespace:             os.Getenv("POD_NAMESPACE"),
		PodName:               os.Getenv("POD_NAME"),
		TargetNamespaces:      splitEnv("CONNECTOR_TARGET_NAMESPACES"),
		RunIdentityNamespaces: splitEnv("CONNECTOR_RUN_IDENTITY_NAMESPACES"),
		OTLPAddr:              os.Getenv("CONNECTOR_OTLP_ADDR"),
		LogForwardAddr:        os.Getenv("CONNECTOR_LOG_FORWARD_ADDR"),
		IdentitySecret:        os.Getenv("CONNECTOR_IDENTITY_SECRET"),
		AdoptedRunLogs:        boolEnv("ADOPTED_RUN_LOGS"),
		ArgoServerURL:         os.Getenv("ARGO_SERVER_URL"),
		ArgoServerCAFile:      os.Getenv("ARGO_SERVER_CA_FILE"),
		ArgoServerToken:       os.Getenv("ARGO_SERVER_TOKEN"),
		Version:               connectorVersion(),
		// More than one server replica runs a connector, and only the leader may act.
		LeaderElection: true,
		ProbeAddr:      "0",
		Metrics:        metricsserver.Options{BindAddress: "0"},
	}
	ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	go func() {
		if err := engine.Run(ctx, cfg, o); err != nil {
			log.Fatalf("embedded connector: %v", err)
		}
	}()
	log.Printf("connector %s running in this process", o.Version)
}

// connectorVersion is the connector module version this binary was built with,
// which is what dagweave shows for the connector.
func connectorVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == connectorModule {
				return d.Version
			}
		}
	}
	return "embedded"
}
