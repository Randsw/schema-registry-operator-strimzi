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
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
)

func TestApplySecurePodDefaultsHardensTokenAndInitContainers(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "init", Image: "busybox:1.36"}}

	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
	dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{Mode: authPlaintext, Protocol: "PLAINTEXT"}, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if dep.Spec.Template.Spec.AutomountServiceAccountToken == nil || *dep.Spec.Template.Spec.AutomountServiceAccountToken {
		t.Error("expected automountServiceAccountToken=false by default")
	}
	if len(dep.Spec.Template.Spec.InitContainers) != 1 {
		t.Fatalf("expected the init container to be preserved, got %d", len(dep.Spec.Template.Spec.InitContainers))
	}
	initSC := dep.Spec.Template.Spec.InitContainers[0].SecurityContext
	if initSC == nil || initSC.AllowPrivilegeEscalation == nil || *initSC.AllowPrivilegeEscalation ||
		initSC.RunAsNonRoot == nil || !*initSC.RunAsNonRoot ||
		initSC.Capabilities == nil || len(initSC.Capabilities.Drop) != 1 || initSC.Capabilities.Drop[0] != "ALL" {
		t.Errorf("expected init container to receive the hardened security defaults, got %+v", initSC)
	}

	// An explicit user opt-in to the service account token is preserved.
	pod := inst.Spec.Template.DeepCopy()
	pod.Spec.AutomountServiceAccountToken = ptr.To(true)
	applySecurePodDefaults(pod)
	if pod.Spec.AutomountServiceAccountToken == nil || !*pod.Spec.AutomountServiceAccountToken {
		t.Error("expected an explicit automountServiceAccountToken=true to be preserved")
	}
}

func TestApplySecurePodDefaults(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
	dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sc := dep.Spec.Template.Spec.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		t.Error("expected runAsNonRoot=true by default")
	}
	if sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("expected seccomp RuntimeDefault by default")
	}
	if sc.FSGroup == nil || *sc.FSGroup != 1000 {
		t.Errorf("expected fsGroup 1000, got %v", sc.FSGroup)
	}
	container := dep.Spec.Template.Spec.Containers[0].SecurityContext
	if container == nil || container.AllowPrivilegeEscalation == nil || *container.AllowPrivilegeEscalation {
		t.Error("expected allowPrivilegeEscalation=false by default")
	}
	if container.Capabilities == nil || len(container.Capabilities.Drop) != 1 || container.Capabilities.Drop[0] != "ALL" {
		t.Errorf("expected all capabilities dropped, got %v", container.Capabilities)
	}
}

func TestManagedSecretVolumeModeIsRestrictive(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	volumes, mounts := buildPodVolumes(inst, inst.Name+tlsSecretSuffix, kafkaAuth{NeedsTruststore: true, NeedsKeystore: true})
	if len(volumes) < 2 || len(mounts) < 2 {
		t.Fatalf("expected JKS and REST TLS volumes, got %d volumes and %d mounts", len(volumes), len(mounts))
	}
	for _, volume := range volumes {
		if volume.Secret != nil {
			if volume.Secret.DefaultMode == nil || *volume.Secret.DefaultMode != 288 {
				t.Errorf("expected Secret volume %q mode 0440, got %v", volume.Name, volume.Secret.DefaultMode)
			}
		}
	}
}
