package controller

import (
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// testControllerOwnerRef builds the controller owner reference a real API
// server would set on a resource managed by the test CR.
func testControllerOwnerRef(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: strimziregistryoperatorv1beta1.GroupVersion.String(),
		Kind:       "StrimziSchemaRegistry",
		Name:       instance.Name,
		UID:        instance.UID,
		Controller: ptrTo(true),
	}
}

// ownForTest marks an object as controlled by the test CR so unit fixtures
// satisfy the same ownership guard production resources do.
func ownForTest(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, obj client.Object) client.Object {
	obj.SetOwnerReferences([]metav1.OwnerReference{testControllerOwnerRef(instance)})
	return obj
}

func ptrTo[T any](value T) *T {
	return &value
}
