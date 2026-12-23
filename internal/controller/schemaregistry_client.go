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
	"errors"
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

// maxRESTResponseBytes bounds REST response bodies so a malformed or hostile
// endpoint cannot exhaust operator memory.
const maxRESTResponseBytes = 1 << 20

// configurationRecheckInterval is how often a successful REST check is
// repeated so out-of-band drift (for example a compatibility level changed
// directly against the registry) is detected and repaired without a
// Kubernetes event.
const configurationRecheckInterval = 5 * time.Minute

// functionalStateOutcome is the structured result of the REST readiness and
// configuration check. Known=false means the check could not be performed
// (for example REST mutual TLS or authenticated endpoints the client is not
// configured for); such outcomes are surfaced as Unknown conditions and never
// gate Ready.
type functionalStateOutcome struct {
	Failed         bool
	FailureReason  string
	FailureMessage string
	// RecheckAfter is 0 when no further REST check is needed; otherwise the
	// caller schedules a jittered requeue for failures or drift detection.
	RecheckAfter time.Duration
}

// SchemaRegistryClient is the narrow REST surface the reconciler uses for
// functional readiness and live configuration. It is injected (nil disables
// the feature, exactly like KafkaWatchMapper) so unit tests can fake it and
// the operator keeps working without REST access when the flag is off.
type SchemaRegistryClient interface {
	GetMode(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error)
	GetConfig(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error)
	PutConfig(ctx context.Context, baseURL string, level string, tlsConf *tls.Config) error
}

// schemaRegistryHTTPError carries the HTTP status so authentication failures
// (401/403 from BASIC- or RBAC-protected registry endpoints) can be reported
// as Unknown instead of marking a healthy service unready.
type schemaRegistryHTTPError struct {
	method string
	path   string
	status int
	body   []byte
}

func (e *schemaRegistryHTTPError) Error() string {
	return fmt.Sprintf("%s %s returned %d: %s", e.method, e.path, e.status, e.body)
}

func isSchemaRegistryAuthError(err error) bool {
	var httpErr *schemaRegistryHTTPError
	return errors.As(err, &httpErr) && (httpErr.status == http.StatusUnauthorized || httpErr.status == http.StatusForbidden)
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
	transport := &http.Transport{TLSClientConfig: tlsConf, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: c.timeout, Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRESTResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(data) > maxRESTResponseBytes {
		return resp.StatusCode, nil, fmt.Errorf("response body exceeds %d byte limit", maxRESTResponseBytes)
	}
	return resp.StatusCode, data, nil
}

func (c *httpSchemaRegistryClient) GetMode(ctx context.Context, baseURL string, tlsConf *tls.Config) (string, error) {
	status, data, err := c.do(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/mode", nil, tlsConf)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", &schemaRegistryHTTPError{method: http.MethodGet, path: "/mode", status: status, body: data}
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
		return "", &schemaRegistryHTTPError{method: http.MethodGet, path: "/config", status: status, body: data}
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
		return &schemaRegistryHTTPError{method: http.MethodPut, path: "/config", status: status, body: data}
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
		caCertSecretName, _ := r.resolveClusterCASecretNames(ctx, instance, clusterName)
		if err := r.Get(ctx, types.NamespacedName{Name: caCertSecretName, Namespace: instance.Namespace}, secret); err != nil {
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

// reconcileFunctionalState adds the operator-side Serving and Configured
// conditions and converges the live compatibility level through the REST
// API. It is best-effort: a registry that cannot be reached marks
// Serving=False/Configured=False and requests a bounded recheck, unsupported
// checks (mutual TLS, unauthenticated client against BASIC/RBAC endpoints)
// mark the condition Unknown without gating Ready, and successful checks
// schedule a periodic drift recheck.
func (r *StrimziSchemaRegistryReconciler) reconcileFunctionalState(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) functionalStateOutcome {
	if r.SchemaRegistryClient == nil {
		return functionalStateOutcome{}
	}
	baseURL := schemaRegistryBaseURL(instance)
	tlsConf, ok := r.schemaRegistryTLSConfig(ctx, instance, logger)
	if !ok {
		logger.V(1).Info("Skipping REST serving check: cannot establish trust for the REST endpoint")
		setFunctionalCondition(instance, "Serving", metav1.ConditionUnknown, "ServingCheckUnsupported",
			"REST serving check is unsupported for this TLS configuration; Ready is not gated by it")
		setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "ConfiguredCheckUnsupported",
			"REST compatibility check is unsupported for this TLS configuration")
		return functionalStateOutcome{}
	}

	mode, err := r.SchemaRegistryClient.GetMode(ctx, baseURL, tlsConf)
	if err != nil {
		if isSchemaRegistryAuthError(err) {
			logger.V(1).Info("REST endpoint requires authentication the operator does not support; reporting Unknown", "Reason", err)
			setFunctionalCondition(instance, "Serving", metav1.ConditionUnknown, "ServingCheckUnauthenticated",
				fmt.Sprintf("REST serving check skipped: registry requires authentication (%v)", err))
			setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "ConfiguredCheckUnauthenticated",
				"REST compatibility check skipped: registry requires authentication")
			return functionalStateOutcome{}
		}
		message := fmt.Sprintf("Schema Registry REST API is not reachable: %v", err)
		setFunctionalCondition(instance, "Serving", metav1.ConditionFalse, "ServingCheckFailed", message)
		setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "ServingUnavailable",
			"REST compatibility check skipped while the registry API is unreachable")
		return functionalStateOutcome{
			Failed:         true,
			FailureReason:  "ServingNotReady",
			FailureMessage: message,
			RecheckAfter:   servingRecheckInterval,
		}
	}
	if mode != "READWRITE" {
		message := fmt.Sprintf("Schema Registry mode is %q, want READWRITE", mode)
		setFunctionalCondition(instance, "Serving", metav1.ConditionFalse, "NotServing", message)
		setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "NotServing",
			"REST compatibility check skipped while the registry is not READWRITE")
		return functionalStateOutcome{
			Failed:         true,
			FailureReason:  "ServingNotReady",
			FailureMessage: message,
			RecheckAfter:   servingRecheckInterval,
		}
	}
	setFunctionalCondition(instance, "Serving", metav1.ConditionTrue, "Serving",
		"Schema Registry REST API is serving (mode READWRITE)")

	// Enforce the live compatibility level. The env var remains the startup
	// default; a live PUT converges a server whose value drifted (or that
	// started with the Confluent default).
	want := instance.Spec.CompatibilityLevel
	if want == "" {
		want = "forward"
	}
	current, err := r.SchemaRegistryClient.GetConfig(ctx, baseURL, tlsConf)
	if err != nil {
		if isSchemaRegistryAuthError(err) {
			logger.V(1).Info("REST config endpoint requires authentication the operator does not support; reporting Unknown", "Reason", err)
			setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "ConfiguredCheckUnauthenticated",
				fmt.Sprintf("REST compatibility check skipped: registry requires authentication (%v)", err))
			return functionalStateOutcome{}
		}
		message := fmt.Sprintf("Failed to read the live compatibility level: %v", err)
		setFunctionalCondition(instance, "Configured", metav1.ConditionFalse, "ConfigCheckFailed", message)
		return functionalStateOutcome{
			Failed:         true,
			FailureReason:  "ConfiguredNotReady",
			FailureMessage: message,
			RecheckAfter:   servingRecheckInterval,
		}
	}
	if strings.EqualFold(current, want) {
		setFunctionalCondition(instance, "Configured", metav1.ConditionTrue, "Configured",
			fmt.Sprintf("Live compatibility level is %s", want))
		return functionalStateOutcome{RecheckAfter: configurationRecheckInterval}
	}
	if err := r.SchemaRegistryClient.PutConfig(ctx, baseURL, want, tlsConf); err != nil {
		if isSchemaRegistryAuthError(err) {
			logger.V(1).Info("REST config update requires authentication the operator does not support; reporting Unknown", "Reason", err)
			setFunctionalCondition(instance, "Configured", metav1.ConditionUnknown, "ConfiguredCheckUnauthenticated",
				fmt.Sprintf("REST compatibility update skipped: registry requires authentication (%v)", err))
			return functionalStateOutcome{}
		}
		logger.Error(err, "Failed to update the live compatibility level", "Current", current, "Desired", want)
		message := fmt.Sprintf("Failed to update the live compatibility level from %s to %s: %v", current, want, err)
		setFunctionalCondition(instance, "Configured", metav1.ConditionFalse, "ConfigUpdateFailed", message)
		return functionalStateOutcome{
			Failed:         true,
			FailureReason:  "ConfiguredNotReady",
			FailureMessage: message,
			RecheckAfter:   servingRecheckInterval,
		}
	}
	logger.Info("Updated the live compatibility level", "Previous", current, "Desired", want)
	setFunctionalCondition(instance, "Configured", metav1.ConditionTrue, "Configured",
		fmt.Sprintf("Live compatibility level converged from %s to %s", current, want))
	return functionalStateOutcome{RecheckAfter: configurationRecheckInterval}
}

// setFunctionalCondition writes one REST condition with the CR generation.
func setFunctionalCondition(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: instance.Generation,
	})
}
