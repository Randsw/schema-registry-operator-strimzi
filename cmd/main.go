/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"strings"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	"go.uber.org/zap/zapcore"
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/controller"
	monitoring "github.com/randsw/schema-registry-operator-strimzi/metrics"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
	// version is stamped at build time with
	// -ldflags "-X main.version=<version>" (see Makefile and Dockerfile).
	version = "dev"
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(strimziregistryoperatorv1beta1.AddToScheme(scheme))
	utilruntime.Must(kafka.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// watchNamespace returns the namespace the manager should restrict its cache
// and watches to, read from the WATCH_NAMESPACE environment variable. The
// helm chart sets it when rbac.namespaceScoped=true so the operator only
// watches its own namespace; an empty value (the default) means the operator
// watches all namespaces (cluster-scoped mode).
func watchNamespace() string {
	return strings.TrimSpace(os.Getenv("WATCH_NAMESPACE"))
}

// managerCacheOptions returns the cache options restricting the manager to
// the given namespace. An empty namespace returns zero options, leaving the
// cache cluster-wide.
func managerCacheOptions(namespace string) cache.Options {
	if namespace == "" {
		return cache.Options{}
	}
	return cache.Options{
		DefaultNamespaces: map[string]cache.Config{
			namespace: {},
		},
	}
}

func main() {
	var metricsAddr string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var enableSchemaRegistryRest bool
	var showVersion bool
	var metricsCertDir, metricsCertName, metricsKeyName string
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.BoolVar(&enableSchemaRegistryRest, "enable-schema-registry-rest", false,
		"Query the Schema Registry REST API to add a Serving condition and converge the live compatibility level")
	flag.BoolVar(&showVersion, "version", false, "Print the operator version and exit")
	flag.StringVar(&metricsCertDir, "metrics-cert-dir", "",
		"Directory containing the metrics server serving certificate (metrics.crt/metrics.key). "+
			"Empty keeps the in-memory self-signed certificate, which is safe because secure metrics enforce authn/authz.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "Metrics serving certificate file name inside --metrics-cert-dir")
	flag.StringVar(&metricsKeyName, "metrics-key-name", "tls.key", "Metrics serving certificate key file name inside --metrics-cert-dir")
	opts := zap.Options{
		Development:     false,
		DestWriter:      os.Stdout,
		StacktraceLevel: zapcore.ErrorLevel,
		Encoder: zapcore.NewJSONEncoder(zapcore.EncoderConfig{
			MessageKey:    "message",
			LevelKey:      "level",
			TimeKey:       "time",
			NameKey:       "name",
			StacktraceKey: "stacktrace",
			FunctionKey:   "func",
			EncodeTime:    zapcore.RFC3339TimeEncoder,
			EncodeLevel:   zapcore.CapitalLevelEncoder,
		}),
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	if showVersion {
		fmt.Println(version)
		return
	}

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	// Register Prometheus metrics
	monitoring.RegisterMetrics()

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	webhookServer := webhook.NewServer(webhook.Options{
		TLSOpts: tlsOpts,
	})

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.19.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		// With SecureServing + FilterProvider, scrapers must authenticate and
		// be authorized for /metrics, so the default in-memory self-signed
		// certificate is an accepted trust trade-off (kubelet/scraper TLS
		// verification still applies when --metrics-cert-dir is set). Set
		// --metrics-cert-dir to serve a CA-issued certificate instead.
		CertDir:  metricsCertDir,
		CertName: metricsCertName,
		KeyName:  metricsKeyName,
		TLSOpts:  tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.19.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// Namespace-scoped mode: when WATCH_NAMESPACE is set (e.g. by the
	// helm chart with rbac.namespaceScoped=true), the manager cache — and
	// therefore every watch and list — is restricted to that namespace. All
	// resources the reconciler touches (the CR, the Kafka CR, Secrets,
	// Deployments, Services, NetworkPolicies) live in the CR's namespace, so
	// a single-namespace cache is sufficient there.
	watchNS := watchNamespace()
	if watchNS != "" {
		setupLog.Info("namespace-scoped mode enabled via WATCH_NAMESPACE", "namespace", watchNS)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  managerCacheOptions(watchNS),
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "94c1580d.randsw.code",
		// Pin the lock contract explicitly: controller-runtime has defaulted
		// to Leases since v0.12, but spelling it out prevents a future
		// dependency bump from silently falling back to a different lock.
		LeaderElectionResourceLock: resourcelock.LeasesResourceLock,
		// Voluntary shutdown (SIGTERM on a rolling update) releases the lease
		// immediately instead of waiting for LeaseDuration. This is safe
		// because main exits immediately after mgr.Start returns; there is no
		// post-stop cleanup that could overlap with a new leader.
		LeaderElectionReleaseOnCancel: true,
		// Lease timings stay at the controller-runtime defaults:
		// LeaseDuration 15s, RenewDeadline 10s, RetryPeriod 2s. A crashed
		// leader's lease therefore expires and a standby takes over within
		// ~15s (plus the new leader's reconcile latency).
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	reconciler := &controller.StrimziSchemaRegistryReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("strimzischemaregistry-controller"),
	}
	if enableSchemaRegistryRest {
		reconciler.SchemaRegistryClient = controller.NewHTTPSchemaRegistryClient()
	}
	if err = reconciler.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "StrimziSchemaRegistry")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
