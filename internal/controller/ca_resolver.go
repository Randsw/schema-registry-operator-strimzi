package controller

import (
	"context"
	"strings"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// resolveClusterCASecretNames returns the Secret names holding the Strimzi
// cluster CA certificate and key for the selected Kafka cluster. By default
// these are the generated Strimzi names (<cluster>-cluster-ca-cert and
// <cluster>-cluster-ca). When the Kafka CR configures a user-supplied cluster
// CA through spec.clusterCa.certificateAndKey.secretName, that Secret holds
// both the certificate and key and is used for both lookups.
func (r *StrimziSchemaRegistryReconciler) resolveClusterCASecretNames(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	clusterName string,
) (certSecretName, keySecretName string) {
	certSecretName = clusterName + clusterCASuffix
	keySecretName = clusterName + clusterCAKeySuffix
	raw := &unstructured.Unstructured{}
	raw.SetGroupVersionKind(schema.GroupVersionKind{Group: "kafka.strimzi.io", Version: "v1", Kind: "Kafka"})
	if err := r.Get(ctx, types.NamespacedName{Name: clusterName, Namespace: instance.Namespace}, raw); err != nil {
		return certSecretName, keySecretName
	}
	secretName, found, err := unstructured.NestedString(raw.Object, "spec", "clusterCa", "certificateAndKey", "secretName")
	if err == nil && found && strings.TrimSpace(secretName) != "" {
		return secretName, secretName
	}
	return certSecretName, keySecretName
}
