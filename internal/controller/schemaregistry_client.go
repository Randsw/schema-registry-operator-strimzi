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

package controller

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// servingRecheckInterval is how often a failed REST serving check is retried
// (jittered). Without it a Serving=False condition set during one reconcile
// stays stale until an unrelated event arrives.
const servingRecheckInterval = time.Minute

// SchemaRegistryClient is the narrow REST surface the reconciler uses for
// functional readiness and live configuration. It is injected (nil disables
// the feature, exactly like KafkaWatchMapper) so unit tests can fake it and
// the operator keeps working without REST access when the flag is off.
type SchemaRegistryClient interface {
	GetMode(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error)
	GetConfig(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error)
	PutConfig(ctx context.Context, baseURL string, level string, tlsConf *tls.Config) error
}

// httpSchemaRegistryClient is the production client: a small JSON-over-HTTP
// implementation with a bounded timeout so a wedged registry never blocks the
// reconcile loop.
type httpSchemaRegistryClient struct {
	timeout time.Duration
}

// NewHTTPSchemaRegistryClient returns the production REST client.
func NewHTTPSchemaRegistryClient() SchemaRegistryClient {
	return &httpSchemaRegistryClient{timeout: 5 * time.Second}
}

func (c *httpSchemaRegistryClient) do(ctx context.Context, method, url string, body any, tlsConf *tls.Config) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/vnd.schemaregistry.v1+json")
	transport := &http.Transport{TLSClientConfig: tlsConf}
	client := &http.Client{Timeout: c.timeout, Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
}

func (c *httpSchemaRegistryClient) GetMode(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error) {
	status, data, err := c.do(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/mode", nil, tlsConf)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("GET /mode returned %d: %s", status, data)
	}
	var result struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	return result.Mode, nil
}

func (c *httpSchemaRegistryClient) GetConfig(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error) {
	status, data, err := c.do(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/config", nil, tlsConf)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("GET /config returned %d: %s", status, data)
	}
	var result struct {
		CompatibilityLevel string `json:"compatibilityLevel"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	return result.CompatibilityLevel, nil
}

func (c *httpSchemaRegistryClient) PutConfig(ctx context.Context, baseURL string, level string, tlsConf *tls.Config) error {
	status, data, err := c.do(ctx, http.MethodPut, strings.TrimRight(baseURL, "/")+"/config",
		map[string]string{"compatibility": level}, tlsConf)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("PUT /config returned %d: %s", status, data)
	}
	return nil
}

// schemaRegistryBaseURL builds the in-cluster Service URL for the REST API.
func schemaRegistryBaseURL(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	scheme := "http"
	port := int32(80)
	if instance.Spec.SecureHTTP {
		scheme = "https"
		port = 443
	}
	if instance.Spec.Service != nil && instance.Spec.Service.Port != nil {
		port = *instance.Spec.Service.Port
	}
	return fmt.Sprintf("%s://%s.%s.svc:%d", scheme, instance.Name, instance.Namespace, port)
}

// schemaRegistryTLSConfig returns a verifying TLS config for the registry
// Service, or ok=false when the operator cannot establish trust (no CA
// material). It deliberately skips mutual TLS: clientauth requires a client
// certificate from the KafkaUser, which is not always available (SASL modes).
func (r *StrimziSchemaRegistryReconciler) schemaRegistryTLSConfig(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (*tls.Config, bool) {
	if !instance.Spec.SecureHTTP {
		return nil, true
	}
	if instance.Spec.ClientAuth {
		return nil, false
	}

	caPEM := []byte(nil)
	// For a cert-manager/user-provided TLS secret the serving chain is not
	// necessarily signed by the Strimzi cluster CA: trust only the ca.crt
	// carried by that same secret, and skip the check when it is absent
	// (e.g. a pre-built JKS secret). Never fall back to the cluster CA for a
	// user secret: a TLS verification failure would otherwise flip Ready to
	// False for a perfectly healthy user-certificate deployment.
	tlsSecretName := effectiveTLSSecretName(instance)
	if isOrdinalHTTPS(instance) && instance.Spec.Certificate != nil {
		tlsSecretName = certManagerTLSSecretNameForOrdinal(instance, 0)
	}
	if name := tlsSecretName; name != "" {
		secret := &corev1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: instance.Namespace}, secret); err != nil {
			logger.V(1).Info("Cannot verify the REST API certificate: TLS secret unavailable", "Secret.Name", name, "Reason", err)
			return nil, false
		}
		caPEM = secret.Data["ca.crt"]
		if len(caPEM) == 0 {
			logger.V(1).Info("Skipping REST serving check: TLS secret has no ca.crt to verify the serving certificate", "Secret.Name", name)
			return nil, false
		}
	} else {
		clusterName, err := getStrimziClusterName(instance)
		if err != nil {
			return nil, false
		}
		secret := &corev1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: clusterName + clusterCASuffix, Namespace: instance.Namespace}, secret); err != nil {
			logger.V(1).Info("Cannot verify the REST API certificate: cluster CA secret unavailable", "Reason", err)
			return nil, false
		}
		caPEM = secret.Data["ca.crt"]
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, false
	}
	return &tls.Config{
		RootCAs:    pool,
		ServerName: instance.Name + "." + instance.Namespace + ".svc",
		MinVersion: tls.VersionTLS12,
	}, true
}

// reconcileFunctionalState adds the operator-side Serving condition and
// converges the live compatibility level through the REST API. It is
// best-effort: a registry that cannot be reached marks Serving=False and
// reports that a recheck is needed (the caller then makes Ready reflect the
// failed serving check), but it never fails reconciliation.
func (r *StrimziSchemaRegistryReconciler) reconcileFunctionalState(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) bool {
	if r.SchemaRegistryClient == nil {
		return false
	}
	baseURL := schemaRegistryBaseURL(instance)
	tlsConf, ok := r.schemaRegistryTLSConfig(ctx, instance, logger)
	if !ok {
		logger.V(1).Info("Skipping REST serving check: cannot establish trust for the REST endpoint")
		return false
	}

	mode, err := r.SchemaRegistryClient.GetMode(ctx, baseURL, tlsConf)
	if err != nil {
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               "Serving",
			Status:             metav1.ConditionFalse,
			Reason:             "ServingCheckFailed",
			Message:            fmt.Sprintf("Schema Registry REST API is not reachable: %v", err),
			ObservedGeneration: instance.Generation,
		})
		return true
	}
	if mode != "READWRITE" {
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               "Serving",
			Status:             metav1.ConditionFalse,
			Reason:             "NotServing",
			Message:            fmt.Sprintf("Schema Registry mode is %q, want READWRITE", mode),
			ObservedGeneration: instance.Generation,
		})
		return true
	}
	meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
		Type:               "Serving",
		Status:             metav1.ConditionTrue,
		Reason:             "Serving",
		Message:            "Schema Registry REST API is serving (mode READWRITE)",
		ObservedGeneration: instance.Generation,
	})

	// Enforce the live compatibility level. The env var remains the startup
	// default; a live PUT converges a server whose value drifted (or that
	// started with the Confluent default).
	want := instance.Spec.CompatibilityLevel
	if want == "" {
		want = "forward"
	}
	current, err := r.SchemaRegistryClient.GetConfig(ctx, baseURL, tlsConf)
	if err != nil {
		logger.V(1).Info("Failed to read the live compatibility level", "Reason", err)
		return false
	}
	if strings.EqualFold(current, want) {
		return false
	}
	if err := r.SchemaRegistryClient.PutConfig(ctx, baseURL, want, tlsConf); err != nil {
		logger.Error(err, "Failed to update the live compatibility level", "Current", current, "Desired", want)
		return false
	}
	logger.Info("Updated the live compatibility level", "Previous", current, "Desired", want)
	return false
}
