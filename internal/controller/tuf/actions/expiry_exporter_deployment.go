package actions

import (
	"context"
	"fmt"
	"strconv"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/traits"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/expiry"
	"github.com/securesign/operator/internal/controller/tuf/serviceresolver"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/utils/kubernetes"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
)

func (i expiryMonitoringAction) applyExporterDeployment(ctx context.Context, instance *rhtasv1.Tuf, exporterLabels map[string]string) error {
	const name = tufConstants.ExpiryExporterName
	exporter := corev1ac.Container().
		WithName(name).
		WithImage(images.Registry.Get(images.TufExpiryExporter)).
		WithCommand("/manager").
		WithArgs(expiry.Command, "--listen-address=:"+strconv.Itoa(tufConstants.ExpiryMetricsPort),
			"--repository-url="+serviceresolver.InternalURL(instance), "--instance="+instance.Name).
		WithPorts(corev1ac.ContainerPort().
			WithName(tufConstants.ExpiryMetricsPortName).
			WithContainerPort(tufConstants.ExpiryMetricsPort).
			WithProtocol(corev1.ProtocolTCP)).
		WithSecurityContext(traits.SSAContainerSecurityContext().WithReadOnlyRootFilesystem(true)).
		WithResources(corev1ac.ResourceRequirements().
			WithRequests(corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("5m"),
				corev1.ResourceMemory: resource.MustParse("32Mi"),
			}).
			WithLimits(corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			}))

	deployment, err := traits.Apply(
		appsv1ac.Deployment(name, instance.Namespace).
			WithSpec(appsv1ac.DeploymentSpec().
				WithReplicas(1).
				WithSelector(metav1ac.LabelSelector().WithMatchLabels(exporterLabels)).
				WithTemplate(corev1ac.PodTemplateSpec().WithLabels(exporterLabels).WithSpec(corev1ac.PodSpec().
					WithSecurityContext(traits.SSAPodSecurityContext()).
					WithServiceAccountName(tufConstants.RBACName).
					WithAutomountServiceAccountToken(false).
					WithContainers(exporter)))),
		traits.ControllerReference[*appsv1ac.DeploymentApplyConfiguration](instance, i.Client),
		traits.Labels[*appsv1ac.DeploymentApplyConfiguration](exporterLabels),
	)
	if err != nil {
		return fmt.Errorf("build exporter Deployment: %w", err)
	}
	live := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: instance.Namespace},
	}
	if err := kubernetes.ApplyOwned(ctx, i.Client, i.apiReader, instance, live, deployment); err != nil {
		return fmt.Errorf("apply exporter Deployment: %w", err)
	}
	return nil
}
