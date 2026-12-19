/*
Copyright 2024 Randsw.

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

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

type kafkaAuthMode int

const (
	authMTLS          kafkaAuthMode = iota // SSL: TLS transport + client cert
	authSASLSSL                            // SASL_SSL: TLS transport + SCRAM-SHA-512
	authSASLPlaintext                      // SASL_PLAINTEXT: SCRAM-SHA-512 only
	authPlaintext                          // PLAINTEXT: no auth
)

type kafkaAuth struct {
	Protocol        string
	Mode            kafkaAuthMode
	NeedsTruststore bool
	NeedsKeystore   bool
	NeedsSASL       bool
	SASLMechanism   string
}

const saslMechanismSCRAMSHA512 = "SCRAM-SHA-512"

// resolveKafkaAuth determines the effective Kafka authentication configuration
// from the StrimziSchemaRegistry security protocol and the referenced KafkaUser.
func resolveKafkaAuth(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, kafkaUser *kafka.KafkaUser) (kafkaAuth, error) {
	protocol := instance.Spec.SecurityProtocol
	if protocol == "" {
		protocol = "SSL"
	}

	// A missing KafkaUser is a dependency-not-ready condition, not an
	// authentication-type mismatch: Strimzi has simply not created the user
	// yet (or the user forgot to apply it). Say so, and state the naming
	// convention, so users do not debug the wrong thing (M-3/M-5).
	userMissingError := func() error {
		return newDependencyNotReadyError("KafkaUser %s/%s not found; create it (it must be named exactly after the StrimziSchemaRegistry) or wait for Strimzi to reconcile it",
			instance.Namespace, instance.Name)
	}

	switch protocol {
	case "SSL":
		if kafkaUser == nil {
			return kafkaAuth{}, userMissingError()
		}
		if kafkaUser.Spec.Authentication == nil || kafkaUser.Spec.Authentication.Type != kafka.TLS_KAFKAUSERAUTHENTICATIONTYPE {
			return kafkaAuth{}, newInvalidSpecError("InvalidKafkaAuth", "security protocol %s requires a KafkaUser with tls authentication", protocol)
		}
		return kafkaAuth{
			Protocol:        protocol,
			Mode:            authMTLS,
			NeedsTruststore: true,
			NeedsKeystore:   true,
			NeedsSASL:       false,
		}, nil
	case "SASL_SSL":
		if kafkaUser == nil {
			return kafkaAuth{}, userMissingError()
		}
		if kafkaUser.Spec.Authentication == nil || kafkaUser.Spec.Authentication.Type != kafka.SCRAM_SHA_512_KAFKAUSERAUTHENTICATIONTYPE {
			return kafkaAuth{}, newInvalidSpecError("InvalidKafkaAuth", "security protocol %s requires a KafkaUser with scram-sha-512 authentication", protocol)
		}
		return kafkaAuth{
			Protocol:        protocol,
			Mode:            authSASLSSL,
			NeedsTruststore: true,
			NeedsKeystore:   false,
			NeedsSASL:       true,
			SASLMechanism:   saslMechanismSCRAMSHA512,
		}, nil
	case "SASL_PLAINTEXT":
		if kafkaUser == nil {
			return kafkaAuth{}, userMissingError()
		}
		if kafkaUser.Spec.Authentication == nil || kafkaUser.Spec.Authentication.Type != kafka.SCRAM_SHA_512_KAFKAUSERAUTHENTICATIONTYPE {
			return kafkaAuth{}, newInvalidSpecError("InvalidKafkaAuth", "security protocol %s requires a KafkaUser with scram-sha-512 authentication", protocol)
		}
		return kafkaAuth{
			Protocol:        protocol,
			Mode:            authSASLPlaintext,
			NeedsTruststore: false,
			NeedsKeystore:   false,
			NeedsSASL:       true,
			SASLMechanism:   saslMechanismSCRAMSHA512,
		}, nil
	case "PLAINTEXT":
		return kafkaAuth{
			Protocol:        protocol,
			Mode:            authPlaintext,
			NeedsTruststore: false,
			NeedsKeystore:   false,
			NeedsSASL:       false,
		}, nil
	default:
		return kafkaAuth{}, newInvalidSpecError("InvalidSecurityProtocol", "unsupported security protocol: %s", protocol)
	}
}

// getKafkaUser returns the KafkaUser CR whose name matches the SchemaRegistry
// instance, or nil when no such KafkaUser exists. The lookup is a direct Get
// by name (the KafkaUser is conventionally named after the CR) instead of
// listing every KafkaUser in the namespace.
func (r *StrimziSchemaRegistryReconciler) getKafkaUser(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ctx context.Context) (*kafka.KafkaUser, error) {
	kafkaUser := &kafka.KafkaUser{}
	err := r.Get(ctx, types.NamespacedName{Name: instance.Name, Namespace: instance.Namespace}, kafkaUser)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	// The KafkaUser must belong to the same Kafka cluster the CR selects.
	// Strimzi sets strimzi.io/cluster on the KafkaUser; consuming credentials
	// from a user of another cluster produces repeated authentication
	// failures (H-3). Skip the check only when the CR has no cluster label at
	// all: production reconciliation rejects that earlier, while focused unit
	// tests construct label-less fixtures.
	if clusterName := instance.Labels[strimziClusterLabel]; clusterName != "" {
		userCluster := kafkaUser.Labels[strimziClusterLabel]
		if userCluster == "" {
			return nil, newInvalidSpecError("InvalidKafkaUser", "KafkaUser %s/%s is missing the %s label; cannot verify it belongs to Kafka cluster %q",
				kafkaUser.Namespace, kafkaUser.Name, strimziClusterLabel, clusterName)
		}
		if userCluster != clusterName {
			return nil, newInvalidSpecError("InvalidKafkaUser", "KafkaUser %s/%s belongs to Kafka cluster %q, but StrimziSchemaRegistry %s/%s selects %q",
				kafkaUser.Namespace, kafkaUser.Name, userCluster, instance.Namespace, instance.Name, clusterName)
		}
	}
	return kafkaUser, nil
}
