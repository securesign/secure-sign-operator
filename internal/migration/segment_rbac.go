package migration

import (
	"context"
	"fmt"

	"github.com/go-logr/logr"
	rhtasv1alpha1 "github.com/securesign/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	segmentRBACName        = "rhtas-segment-backup-job"
	namespacedNamePattern  = segmentRBACName + "-%s"
	clusterWideNamePattern = segmentRBACName + "-%s-%s"
	openshiftMonitoringNS  = "openshift-monitoring"
)

type SegmentRBACCleanup struct {
	Client client.Client
	Log    logr.Logger
}

func (c *SegmentRBACCleanup) Start(ctx context.Context) error {
	c.Log.Info("cleaning up legacy segment backup RBAC resources")

	var securesigns rhtasv1alpha1.SecuresignList
	if err := c.Client.List(ctx, &securesigns); err != nil {
		c.Log.Error(err, "unable to list Securesign CRs for segment RBAC cleanup")
		return nil
	}

	for _, ss := range securesigns.Items {
		ns := ss.Namespace
		c.Log.Info("cleaning up segment RBAC for namespace", "namespace", ns)

		resources := []client.Object{
			&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
				Name: segmentRBACName, Namespace: ns,
			}},
			&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf(namespacedNamePattern, ns), Namespace: openshiftMonitoringNS,
			}},
			&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf(namespacedNamePattern, ns), Namespace: openshiftMonitoringNS,
			}},
			&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf(clusterWideNamePattern, ns, "clusterMonitoringRoleBinding"),
			}},
			&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf(clusterWideNamePattern, ns, "clusterRole"),
			}},
			&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf(clusterWideNamePattern, ns, "clusterRoleBinding"),
			}},
		}

		for _, obj := range resources {
			if err := client.IgnoreNotFound(c.Client.Delete(ctx, obj)); err != nil {
				c.Log.Error(err, "failed to delete legacy segment RBAC resource",
					"kind", obj.GetObjectKind().GroupVersionKind().Kind,
					"name", obj.GetName(),
					"namespace", obj.GetNamespace(),
				)
			}
		}
	}

	c.Log.Info("segment RBAC cleanup complete")
	return nil
}
