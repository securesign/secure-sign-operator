package actions

import (
	"context"
	"fmt"
	"testing"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/labels"
	testAction "github.com/securesign/operator/internal/testing/action"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestSegmentRBACCleanup_DeletesOnlyOwnedObjects(t *testing.T) {
	g := NewWithT(t)
	ctx := context.Background()
	const ns = "tenant"

	owned := func(instanceNamespace string) map[string]string {
		return map[string]string{
			labels.LabelAppPartOf:    constants.AppName,
			labels.LabelAppComponent: SegmentBackupJobName,
			labels.LabelAppNamespace: instanceNamespace,
		}
	}
	meta := func(name, namespace string, l map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: l}
	}

	ownedSA := &corev1.ServiceAccount{ObjectMeta: meta(SegmentRBACName, ns, owned(ns))}
	ownedClusterRole := &rbacv1.ClusterRole{ObjectMeta: meta(fmt.Sprintf(clusterWideNamePattern, ns, "clusterRole"), "", owned(ns))}
	// same name as the legacy object, but not created by the operator
	unlabeledBinding := &rbacv1.ClusterRoleBinding{ObjectMeta: meta(fmt.Sprintf(clusterWideNamePattern, ns, "clusterRoleBinding"), "", nil)}
	// labeled for a different Securesign namespace
	foreignRole := &rbacv1.Role{ObjectMeta: meta(fmt.Sprintf(namespacedNamePattern, ns), OpenshiftMonitoringNS, owned("other"))}

	scheme := runtime.NewScheme()
	g.Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
	byName := func(o client.Object) []string { return []string{o.GetName()} }
	builder := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(ownedSA, ownedClusterRole, unlabeledBinding, foreignRole)
	for _, obj := range []client.Object{&corev1.ServiceAccount{}, &rbacv1.Role{}, &rbacv1.RoleBinding{}, &rbacv1.ClusterRole{}, &rbacv1.ClusterRoleBinding{}} {
		builder = builder.WithIndex(obj, "metadata.name", byName)
	}
	c := builder.Build()

	instance := &rhtasv1.Securesign{ObjectMeta: metav1.ObjectMeta{Name: "securesign", Namespace: ns}}
	a := testAction.PrepareAction(c, NewSBJRBACAction())
	g.Expect(action.IsContinue(a.Handle(ctx, instance))).To(BeTrue())

	exists := func(o client.Object) bool { return c.Get(ctx, client.ObjectKeyFromObject(o), o) == nil }
	g.Expect(exists(ownedSA)).To(BeFalse(), "owned ServiceAccount should be deleted")
	g.Expect(exists(ownedClusterRole)).To(BeFalse(), "owned ClusterRole should be deleted")
	g.Expect(exists(unlabeledBinding)).To(BeTrue(), "unlabeled ClusterRoleBinding must be kept")
	g.Expect(exists(foreignRole)).To(BeTrue(), "Role labeled for another namespace must be kept")
}
