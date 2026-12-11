package actions

import (
	"context"
	"fmt"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	v1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const segmentBackupJobComponentName = "segment-backup-installation"

const (
	namespacedNamePattern  = SegmentRBACName + "-%s"
	clusterWideNamePattern = SegmentRBACName + "-%s" + "-%s"
	OpenshiftMonitoringNS  = "openshift-monitoring"
)

func NewSBJRBACAction() action.Action[*rhtasv1.Securesign] {
	return &rbacAction{}
}

type rbacAction struct {
	action.BaseAction
}

func (i rbacAction) Name() string {
	return "ensure RBAC for segment job"
}

func (i rbacAction) CanHandle(_ context.Context, instance *rhtasv1.Securesign) bool {
	return true
}

func (i rbacAction) Handle(ctx context.Context, instance *rhtasv1.Securesign) *action.Result {
	result := i.cleanupResource(ctx, instance, &v1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      SegmentRBACName,
			Namespace: instance.Namespace,
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	result = i.cleanupResource(ctx, instance, &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf(namespacedNamePattern, instance.Namespace),
			Namespace: OpenshiftMonitoringNS,
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	result = i.cleanupResource(ctx, instance, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf(namespacedNamePattern, instance.Namespace),
			Namespace: OpenshiftMonitoringNS,
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	result = i.cleanupResource(ctx, instance, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf(clusterWideNamePattern, instance.Namespace, "clusterMonitoringRoleBinding"),
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	result = i.cleanupResource(ctx, instance, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf(clusterWideNamePattern, instance.Namespace, "clusterRole"),
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	result = i.cleanupResource(ctx, instance, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf(clusterWideNamePattern, instance.Namespace, "clusterRoleBinding"),
		},
	})
	if !action.IsContinue(result) {
		return result
	}

	return i.Continue()
}

func (i rbacAction) cleanupResource(ctx context.Context, instance *rhtasv1.Securesign, object client.Object) *action.Result {
	err := i.Client.Get(ctx, client.ObjectKeyFromObject(object), object)
	if apierrors.IsNotFound(err) {
		return i.Continue()
	}
	if err != nil {
		return i.Error(ctx, fmt.Errorf("could not inspect legacy RBAC resource %s: %w", object.GetName(), err), instance,
			metav1.Condition{
				Type:    MetricsCondition,
				Status:  metav1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: err.Error(),
			})
	}

	if !isLegacySegmentRBAC(instance, object) {
		i.Logger.Info("skipping deletion of RBAC resource without matching RHTAS ownership labels",
			"kind", fmt.Sprintf("%T", object),
			"name", object.GetName(),
			"namespace", object.GetNamespace(),
		)
		return i.Continue()
	}

	uid := object.GetUID()
	if uid == "" {
		err = fmt.Errorf("refusing to delete legacy RBAC resource %s without a UID", object.GetName())
		return i.Error(ctx, err, instance,
			metav1.Condition{
				Type:    MetricsCondition,
				Status:  metav1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: err.Error(),
			})
	}

	if err := i.Client.Delete(ctx, object, &client.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	}); err != nil && !apierrors.IsNotFound(err) {
		return i.Error(ctx, err, instance,
			metav1.Condition{
				Type:    MetricsCondition,
				Status:  metav1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: err.Error(),
			})
	}
	return i.Continue()
}

func isLegacySegmentRBAC(instance *rhtasv1.Securesign, object client.Object) bool {
	expected := labels.For(segmentBackupJobComponentName, SegmentBackupCronJobName, instance.Name)
	expected[labels.LabelAppNamespace] = instance.Namespace
	actual := object.GetLabels()
	for key, value := range expected {
		if actual[key] != value {
			return false
		}
	}
	return true
}
