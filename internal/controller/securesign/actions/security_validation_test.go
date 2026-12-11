//go:build securityvalidation

package actions

import (
	"testing"

	"github.com/go-logr/logr"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/labels"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestSecurityTenantReconcilePreservesUnownedPlatformRBAC(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := rhtasv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	instance := &rhtasv1.Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant", Namespace: "security-validation"},
	}
	unowned := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: "rhtas-segment-backup-job-security-validation-clusterRole",
		},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get"},
		}},
	}
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance, unowned).Build()
	a := NewSBJRBACAction()
	a.InjectClient(cli)
	a.InjectLogger(logr.Discard())
	a.InjectRecorder(events.NewFakeRecorder(20))
	a.Handle(t.Context(), instance)
	actual := &rbacv1.ClusterRole{}
	if err := cli.Get(t.Context(), client.ObjectKeyFromObject(unowned), actual); err != nil {
		t.Fatalf("tenant reconciliation must preserve unowned platform RBAC: %v", err)
	}
	if len(actual.Rules) != 1 || len(actual.Rules[0].Verbs) != 1 || actual.Rules[0].Verbs[0] != "get" {
		t.Fatal("tenant reconciliation changed unowned platform RBAC rules")
	}
}

func TestSecurityTenantReconcileRemovesOwnedLegacyPlatformRBAC(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := rhtasv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	instance := &rhtasv1.Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant", Namespace: "security-validation", UID: types.UID("securesign-uid")},
	}
	legacy := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "rhtas-segment-backup-job-security-validation-clusterRole",
			UID:    types.UID("legacy-rbac-uid"),
			Labels: labels.For(segmentBackupJobComponentName, SegmentBackupCronJobName, instance.Name),
		},
	}
	legacy.Labels[labels.LabelAppNamespace] = instance.Namespace
	cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(instance, legacy).Build()
	a := NewSBJRBACAction()
	a.InjectClient(cli)
	a.InjectLogger(logr.Discard())
	a.InjectRecorder(events.NewFakeRecorder(20))

	a.Handle(t.Context(), instance)

	actual := &rbacv1.ClusterRole{}
	if err := cli.Get(t.Context(), client.ObjectKeyFromObject(legacy), actual); err == nil {
		t.Fatal("owned legacy platform RBAC should be removed")
	} else if !apierrors.IsNotFound(err) {
		t.Fatalf("getting cleaned legacy RBAC: %v", err)
	}
}
