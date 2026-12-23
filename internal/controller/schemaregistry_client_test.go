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
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
)

type fakeSchemaRegistryClient struct {
	mode      string
	modeErr   error
	config    string
	configErr error
	putLevels []string
	putErr    error
}

func (f *fakeSchemaRegistryClient) GetMode(context.Context, string, *tls.Config) (string, error) {
	return f.mode, f.modeErr
}

func (f *fakeSchemaRegistryClient) GetConfig(context.Context, string, *tls.Config) (string, error) {
	return f.config, f.configErr
}

func (f *fakeSchemaRegistryClient) PutConfig(_ context.Context, _ string, level string, _ *tls.Config) error {
	f.putLevels = append(f.putLevels, level)
	return f.putErr
}

func TestSchemaRegistryBaseURL(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = false
	if got := schemaRegistryBaseURL(inst); got != "http://test-sr.default.svc:80" {
		t.Errorf("unexpected plain URL %q", got)
	}
	inst.Spec.SecureHTTP = true
	if got := schemaRegistryBaseURL(inst); got != "https://test-sr.default.svc:443" {
		t.Errorf("unexpected secure URL %q", got)
	}
	port := int32(9443)
	inst.Spec.Service = &strimziregistryoperatorv1beta1.Service{Port: &port}
	if got := schemaRegistryBaseURL(inst); got != "https://test-sr.default.svc:9443" {
		t.Errorf("unexpected overridden-port URL %q", got)
	}
}

func TestReconcileFunctionalState(t *testing.T) {
	tests := []struct {
		name              string
		client            *fakeSchemaRegistryClient
		wantServingStatus metav1.ConditionStatus
		wantServingReason string
		wantConfigStatus  metav1.ConditionStatus
		wantConfigReason  string
		wantFailed        bool
		wantPut           []string
		wantRecheck       bool
	}{
		{
			name:              "READWRITE with matching config",
			client:            &fakeSchemaRegistryClient{mode: "READWRITE", config: "FORWARD"},
			wantServingStatus: metav1.ConditionTrue,
			wantServingReason: "Serving",
			wantConfigStatus:  metav1.ConditionTrue,
			wantConfigReason:  "Configured",
			wantRecheck:       true,
		},
		{
			name:              "READWRITE converges drifted config",
			client:            &fakeSchemaRegistryClient{mode: "READWRITE", config: "BACKWARD"},
			wantServingStatus: metav1.ConditionTrue,
			wantServingReason: "Serving",
			wantConfigStatus:  metav1.ConditionTrue,
			wantConfigReason:  "Configured",
			wantPut:           []string{"forward"},
			wantRecheck:       true,
		},
		{
			name:              "READONLY is not serving",
			client:            &fakeSchemaRegistryClient{mode: "READONLY"},
			wantServingStatus: metav1.ConditionFalse,
			wantServingReason: "NotServing",
			wantConfigStatus:  metav1.ConditionUnknown,
			wantConfigReason:  "NotServing",
			wantFailed:        true,
			wantRecheck:       true,
		},
		{
			name:              "unreachable registry",
			client:            &fakeSchemaRegistryClient{modeErr: errors.New("connection refused")},
			wantServingStatus: metav1.ConditionFalse,
			wantServingReason: "ServingCheckFailed",
			wantConfigStatus:  metav1.ConditionUnknown,
			wantConfigReason:  "ServingUnavailable",
			wantFailed:        true,
			wantRecheck:       true,
		},
		{
			name:              "GetConfig failure marks Configured=False",
			client:            &fakeSchemaRegistryClient{mode: "READWRITE", configErr: errors.New("boom")},
			wantServingStatus: metav1.ConditionTrue,
			wantServingReason: "Serving",
			wantConfigStatus:  metav1.ConditionFalse,
			wantConfigReason:  "ConfigCheckFailed",
			wantFailed:        true,
			wantRecheck:       true,
		},
		{
			name:              "PUT failure marks Configured=False while Serving stays true",
			client:            &fakeSchemaRegistryClient{mode: "READWRITE", config: "BACKWARD", putErr: errors.New("boom")},
			wantServingStatus: metav1.ConditionTrue,
			wantServingReason: "Serving",
			wantConfigStatus:  metav1.ConditionFalse,
			wantConfigReason:  "ConfigUpdateFailed",
			wantFailed:        true,
			wantPut:           []string{"forward"},
			wantRecheck:       true,
		},
		{
			name:              "authenticated endpoint reports Unknown without gating",
			client:            &fakeSchemaRegistryClient{modeErr: &schemaRegistryHTTPError{status: 401, body: []byte("unauthorized")}},
			wantServingStatus: metav1.ConditionUnknown,
			wantServingReason: "ServingCheckUnauthenticated",
			wantConfigStatus:  metav1.ConditionUnknown,
			wantConfigReason:  "ConfiguredCheckUnauthenticated",
			wantFailed:        false,
			wantRecheck:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.SecureHTTP = false
			inst.Spec.CompatibilityLevel = "forward"
			r := &StrimziSchemaRegistryReconciler{SchemaRegistryClient: tc.client}
			outcome := r.reconcileFunctionalState(context.Background(), inst, logr.Logger{})
			if outcome.Failed != tc.wantFailed {
				t.Errorf("outcome.Failed = %v, want %v", outcome.Failed, tc.wantFailed)
			}
			if (outcome.RecheckAfter > 0) != tc.wantRecheck {
				t.Errorf("outcome.RecheckAfter = %v, want recheck=%v", outcome.RecheckAfter, tc.wantRecheck)
			}

			serving := meta.FindStatusCondition(inst.Status.Conditions, "Serving")
			if serving == nil {
				t.Fatal("expected a Serving condition")
			}
			if serving.Status != tc.wantServingStatus || serving.Reason != tc.wantServingReason {
				t.Errorf("expected Serving=%s/%s, got %s/%s (%s)",
					tc.wantServingStatus, tc.wantServingReason, serving.Status, serving.Reason, serving.Message)
			}
			configured := meta.FindStatusCondition(inst.Status.Conditions, "Configured")
			if configured == nil {
				t.Fatal("expected a Configured condition")
			}
			if configured.Status != tc.wantConfigStatus || configured.Reason != tc.wantConfigReason {
				t.Errorf("expected Configured=%s/%s, got %s/%s (%s)",
					tc.wantConfigStatus, tc.wantConfigReason, configured.Status, configured.Reason, configured.Message)
			}
			if len(tc.client.putLevels) != len(tc.wantPut) {
				t.Fatalf("expected PutConfig calls %v, got %v", tc.wantPut, tc.client.putLevels)
			}
			for i, want := range tc.wantPut {
				if tc.client.putLevels[i] != want {
					t.Errorf("expected PUT level %q, got %q", want, tc.client.putLevels[i])
				}
			}
		})
	}
}

func TestReconcileFunctionalStateUnsupportedTLSIsUnknown(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.ClientAuth = true
	r := &StrimziSchemaRegistryReconciler{SchemaRegistryClient: &fakeSchemaRegistryClient{mode: "READWRITE"}}
	outcome := r.reconcileFunctionalState(context.Background(), inst, logr.Logger{})
	if outcome.Failed || outcome.RecheckAfter != 0 {
		t.Fatalf("unsupported REST TLS must not fail or requeue, got %+v", outcome)
	}
	serving := meta.FindStatusCondition(inst.Status.Conditions, "Serving")
	if serving == nil || serving.Status != metav1.ConditionUnknown || serving.Reason != "ServingCheckUnsupported" {
		t.Fatalf("expected Serving=Unknown/ServingCheckUnsupported, got %+v", serving)
	}
	configured := meta.FindStatusCondition(inst.Status.Conditions, "Configured")
	if configured == nil || configured.Status != metav1.ConditionUnknown || configured.Reason != "ConfiguredCheckUnsupported" {
		t.Fatalf("expected Configured=Unknown/ConfiguredCheckUnsupported, got %+v", configured)
	}
}

func TestHTTPSchemaRegistryClient(t *testing.T) {
	var gotPut string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/mode":
			_ = json.NewEncoder(w).Encode(map[string]string{"mode": "READWRITE"})
		case "/config":
			if req.Method == http.MethodPut {
				var body map[string]string
				_ = json.NewDecoder(req.Body).Decode(&body)
				gotPut = body["compatibility"]
				_ = json.NewEncoder(w).Encode(map[string]string{"compatibility": gotPut})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"compatibilityLevel": "FULL"})
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	client := NewHTTPSchemaRegistryClient()
	ctx := context.Background()
	if mode, err := client.GetMode(ctx, server.URL, nil); err != nil || mode != "READWRITE" {
		t.Fatalf("GetMode = %q, %v", mode, err)
	}
	if level, err := client.GetConfig(ctx, server.URL, nil); err != nil || level != "FULL" {
		t.Fatalf("GetConfig = %q, %v", level, err)
	}
	if err := client.PutConfig(ctx, server.URL, "full", nil); err != nil {
		t.Fatalf("PutConfig failed: %v", err)
	}
	if gotPut != "full" {
		t.Errorf("expected the PUT body compatibility=full, got %q", gotPut)
	}
}

func TestSchemaRegistryTLSConfig(t *testing.T) {
	scheme := newErrorPathScheme()
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate a CA: %v", err)
	}
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}

	clusterCA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCASuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(clusterCA).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	conf, ok := r.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{})
	if !ok || conf == nil || conf.RootCAs == nil {
		t.Fatalf("expected a verifying TLS config from the cluster CA, got ok=%v conf=%+v", ok, conf)
	}
	if conf.ServerName != "test-sr.default.svc" {
		t.Errorf("unexpected ServerName %q", conf.ServerName)
	}

	// The cert-manager/user secret's ca.crt takes precedence.
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	inst.Spec.TLSSecretName = "user-tls"
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(userSecret).Build()
	r2 := &StrimziSchemaRegistryReconciler{Client: c2, Scheme: scheme}
	if _, ok := r2.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{}); !ok {
		t.Error("expected the user secret's ca.crt to be used")
	}

	// A user TLS secret without ca.crt cannot be verified: skip the check
	// rather than falling back to the cluster CA and marking a healthy
	// deployment unserving.
	userSecretNoCA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "user-tls-no-ca", Namespace: inst.Namespace},
		Data:       map[string][]byte{"tls-keystore.jks": []byte("jks")},
	}
	inst.Spec.TLSSecretName = "user-tls-no-ca"
	c3 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(userSecretNoCA, clusterCA).Build()
	r4 := &StrimziSchemaRegistryReconciler{Client: c3, Scheme: scheme}
	if _, ok := r4.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{}); ok {
		t.Error("expected a user TLS secret without ca.crt to skip the REST check")
	}
	inst.Spec.TLSSecretName = "user-tls"

	// REST mutual TLS needs a client certificate the operator does not hold.
	inst.Spec.ClientAuth = true
	if _, ok := r2.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{}); ok {
		t.Error("expected the clientauth path to skip the REST check")
	}
	inst.Spec.ClientAuth = false

	// Plain HTTP needs no TLS config.
	inst.Spec.SecureHTTP = false
	if conf, ok := r2.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{}); !ok || conf != nil {
		t.Errorf("expected no TLS config for plain HTTP, got ok=%v conf=%+v", ok, conf)
	}

	// No CA material means the check cannot be verified.
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	empty := fake.NewClientBuilder().WithScheme(scheme).Build()
	r3 := &StrimziSchemaRegistryReconciler{Client: empty, Scheme: scheme}
	if _, ok := r3.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{}); ok {
		t.Error("expected the check to be skipped without CA material")
	}
}

func TestHTTPSchemaRegistryClientErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/mode" {
			_, _ = w.Write([]byte("not-json"))
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	client := NewHTTPSchemaRegistryClient()
	ctx := context.Background()
	if _, err := client.GetMode(ctx, server.URL, nil); err == nil {
		t.Error("expected a JSON decode error for a malformed /mode response")
	}
	if _, err := client.GetConfig(ctx, server.URL, nil); err == nil {
		t.Error("expected an error for a 500 /config response")
	}
	if err := client.PutConfig(ctx, server.URL, "full", nil); err == nil {
		t.Error("expected an error for a 500 PUT /config response")
	}
}

func TestReconcileServingSuccessKeepsReady(t *testing.T) {
	f := newSteadyStateFixture(t)
	f.r.SchemaRegistryClient = &fakeSchemaRegistryClient{mode: "READWRITE", config: "backward"}
	ctx := context.Background()

	dep := &apps.Deployment{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, dep); err != nil {
		t.Fatalf("failed to get Deployment fixture: %v", err)
	}
	dep.Status = apps.DeploymentStatus{
		Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: dep.Generation,
	}
	if err := f.r.Status().Update(ctx, dep); err != nil {
		t.Fatalf("failed to mark Deployment ready: %v", err)
	}

	result, err := reconcileFixture(t, f)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if result.RequeueAfter <= 0 {
		t.Errorf("expected periodic compatibility drift recheck after a successful REST check, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	serving := meta.FindStatusCondition(stored.Status.Conditions, "Serving")
	if serving == nil || serving.Status != metav1.ConditionTrue {
		t.Fatalf("expected Serving=True, got %+v", serving)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != "Ready" {
		t.Fatalf("expected Ready=True/Ready, got %+v", ready)
	}
	if stored.Status.Status != "Ok" {
		t.Errorf("expected status.status Ok, got %q", stored.Status.Status)
	}
}

func TestHTTPSchemaRegistryClientFailureModes(t *testing.T) {
	ctx := context.Background()

	t.Run("5xx response carries status and body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "upstream down", http.StatusServiceUnavailable)
		}))
		defer server.Close()
		_, err := NewHTTPSchemaRegistryClient().GetMode(ctx, server.URL, nil)
		if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "upstream down") {
			t.Fatalf("expected a 503 error carrying the response body, got %v", err)
		}
	})

	t.Run("timeout returns an error instead of hanging", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(200 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]string{"mode": "READWRITE"})
		}))
		defer server.Close()
		client := &httpSchemaRegistryClient{timeout: 20 * time.Millisecond}
		start := time.Now()
		_, err := client.GetMode(ctx, server.URL, nil)
		if err == nil {
			t.Fatal("expected a timeout error")
		}
		if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
			t.Errorf("client did not honor its timeout: took %v", elapsed)
		}
	})

	t.Run("tls server name mismatch is rejected", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"mode": "READWRITE"})
		}))
		defer server.Close()
		pool := x509.NewCertPool()
		pool.AddCert(server.Certificate())
		conf := &tls.Config{RootCAs: pool, ServerName: "wrong.invalid", MinVersion: tls.VersionTLS12}
		_, err := NewHTTPSchemaRegistryClient().GetMode(ctx, server.URL, conf)
		if err == nil {
			t.Fatal("expected a TLS hostname verification error")
		}
		if !strings.Contains(err.Error(), "certificate") && !strings.Contains(err.Error(), "valid for") {
			t.Errorf("expected a certificate verification error, got %v", err)
		}
	})
}

func TestSchemaRegistryTLSConfigTrustsUserCAInsteadOfClusterCA(t *testing.T) {
	scheme := newErrorPathScheme()
	clusterCA, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate cluster CA: %v", err)
	}
	userCA, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate user CA: %v", err)
	}
	userLeaf, err := testutil.GenerateTestUserCert(userCA, "")
	if err != nil {
		t.Fatalf("failed to generate user leaf: %v", err)
	}
	clusterLeaf, err := testutil.GenerateTestUserCert(clusterCA, "")
	if err != nil {
		t.Fatalf("failed to generate cluster leaf: %v", err)
	}

	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = "user-tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(userCA.CACertPEM)},
	}
	clusterSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCASuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(clusterCA.CACertPEM)},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(userSecret, clusterSecret).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	conf, ok := r.schemaRegistryTLSConfig(context.Background(), inst, logr.Logger{})
	if !ok || conf == nil || conf.RootCAs == nil {
		t.Fatalf("expected a verifying TLS config from the user secret CA, got ok=%v conf=%+v", ok, conf)
	}

	parseLeaf := func(pemText string) *x509.Certificate {
		block, _ := pem.Decode([]byte(pemText))
		if block == nil {
			t.Fatalf("failed to decode leaf certificate PEM")
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("failed to parse leaf certificate: %v", err)
		}
		return leaf
	}
	verify := func(leaf *x509.Certificate) error {
		_, err := leaf.Verify(x509.VerifyOptions{
			Roots:     conf.RootCAs,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		})
		return err
	}
	if err := verify(parseLeaf(userLeaf.UserCertPEM)); err != nil {
		t.Errorf("user CA leaf must verify with the user-provided ca.crt: %v", err)
	}
	if err := verify(parseLeaf(clusterLeaf.UserCertPEM)); err == nil {
		t.Error("cluster CA leaf must not verify against the user-provided ca.crt")
	}
}
