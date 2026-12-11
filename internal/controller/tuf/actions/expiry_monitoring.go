package actions

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/controller/traits"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/expiry"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"github.com/securesign/operator/internal/utils/kubernetes/servicemonitor"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ExpiryMonitoringAvailable reports whether the OpenShift packaging provided the
// exporter image. It does not consider the instance's own switches.
func ExpiryMonitoringAvailable() bool {
	return kubernetes.IsOpenShift() && images.Registry.Get(images.TufExpiryExporter) != ""
}

// MonitoringKinds are the optional monitoring.coreos.com types this feature owns.
var MonitoringKinds = []string{"ServiceMonitor", "PrometheusRule"}

// MonitoringObject returns an empty object of one of [MonitoringKinds].
func MonitoringObject(kind string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(schema.GroupVersionKind{Group: "monitoring.coreos.com", Version: "v1", Kind: kind})
	return object
}

// MonitoringAPIMissing reports whether the cluster still lacks the optional
// monitoring.coreos.com types. A controller cannot watch a type that is not
// served, so this decides both whether to register the watches and whether the
// controller has to poll instead.
func MonitoringAPIMissing(mapper meta.RESTMapper) bool {
	for _, kind := range MonitoringKinds {
		if _, err := mapper.RESTMapping(schema.GroupKind{Group: "monitoring.coreos.com", Kind: kind}, "v1"); err != nil {
			return true
		}
	}
	return false
}

func NewExpiryMonitoringAction(apiReader client.Reader) *expiryMonitoringAction {
	return &expiryMonitoringAction{apiReader: apiReader}
}

type expiryMonitoringAction struct {
	action.BaseAction
	apiReader  client.Reader
	needsRetry bool
}

func (i expiryMonitoringAction) Name() string {
	return "create TUF expiration monitoring"
}

// CanHandle stays true on OpenShift when monitoring is disabled or its image is
// removed, so that resources created earlier are cleaned up.
func (i expiryMonitoringAction) CanHandle(_ context.Context, instance *rhtasv1.Tuf) bool {
	return kubernetes.IsOpenShift() && state.FromInstance(instance, constants.ReadyCondition) >= state.Creating
}

// NeedsRetry lets the controller schedule a retry after the serving actions run.
func (i *expiryMonitoringAction) NeedsRetry() bool {
	return i.needsRetry
}

// Handle never blocks TUF reconciliation. Monitoring failures are reported as a
// Warning Event and retried after the chain continues.
func (i *expiryMonitoringAction) Handle(ctx context.Context, instance *rhtasv1.Tuf) *action.Result {
	err := i.reconcileMonitoring(ctx, instance)
	i.needsRetry = err != nil
	if err != nil {
		i.Logger.Error(err, "could not configure TUF expiration monitoring")
		i.Recorder.Eventf(instance, nil, corev1.EventTypeWarning, "TufExpiryMonitoringFailed", "Failed",
			"Could not configure TUF expiration monitoring: %v", err)
	}
	return i.Continue()
}

func (i expiryMonitoringAction) reconcileMonitoring(ctx context.Context, instance *rhtasv1.Tuf) error {
	available := ExpiryMonitoringAvailable()
	alertingEnabled := available && instance.ExpiryAlertingEnabled()
	var cleanupErr error
	if !alertingEnabled {
		cleanupErr = errors.Join(
			i.deleteMonitoringResource(ctx, instance, "ServiceMonitor"),
			i.deleteMonitoringResource(ctx, instance, "PrometheusRule"),
		)
	}
	if !available || !instance.ExpiryMetricsEnabled() {
		deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryExporterName, Namespace: instance.Namespace}}
		service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace}}
		return errors.Join(cleanupErr, i.deleteOwned(ctx, instance, deployment, "exporter Deployment"),
			i.deleteOwned(ctx, instance, service, "metrics Service"))
	}

	exporterLabels := labels.For(tufConstants.ComponentName, tufConstants.ExpiryExporterName, instance.Name)
	serviceLabels := labels.For(tufConstants.ComponentName, tufConstants.ExpiryMetricsName, instance.Name)
	metricsErr := errors.Join(i.applyExporterDeployment(ctx, instance, exporterLabels),
		i.applyService(ctx, instance, serviceLabels, exporterLabels))

	if !alertingEnabled {
		return errors.Join(cleanupErr, metricsErr)
	}

	objectMeta, err := traits.Apply(
		metav1ac.ObjectMeta().WithName(tufConstants.ExpiryMetricsName).WithNamespace(instance.Namespace),
		traits.ControllerReference[*metav1ac.ObjectMetaApplyConfiguration](instance, i.Client),
		traits.Labels[*metav1ac.ObjectMetaApplyConfiguration](serviceLabels),
	)
	if err != nil {
		return errors.Join(metricsErr, err)
	}
	return errors.Join(metricsErr, i.applyMonitor(ctx, instance, objectMeta, serviceLabels), i.applyRules(ctx, objectMeta, instance))
}

func (i expiryMonitoringAction) deleteMonitoringResource(ctx context.Context, instance *rhtasv1.Tuf, kind string) error {
	object := MonitoringObject(kind)
	object.SetName(tufConstants.ExpiryMetricsName)
	object.SetNamespace(instance.Namespace)
	return i.deleteOwned(ctx, instance, object, kind)
}

// deleteOwned removes an object only when this instance controls it and
// reconciliation is not paused for it. Opting out must not destroy a resource
// the operator does not own, and the pause annotation is the documented way to
// hand-tune the generated rules, so it has to hold for deletion as well as for
// apply. The preconditions close the gap between the read and the delete.
func (i expiryMonitoringAction) deleteOwned(ctx context.Context, instance *rhtasv1.Tuf, object client.Object, kind string) error {
	if err := i.apiReader.Get(ctx, client.ObjectKeyFromObject(object), object); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("read %s before deletion: %w", kind, err)
	}

	if paused, found := object.GetAnnotations()[annotations.PausedReconciliation]; found {
		if isPaused, _ := strconv.ParseBool(paused); isPaused {
			return nil
		}
	}
	if !metav1.IsControlledBy(object, instance) {
		i.Logger.Info("not deleting a TUF monitoring resource owned by something else", "kind", kind, "name", object.GetName())
		return nil
	}

	uid, resourceVersion := object.GetUID(), object.GetResourceVersion()
	if err := i.Client.Delete(ctx, object, client.Preconditions{UID: &uid, ResourceVersion: &resourceVersion}); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("delete %s: %w", kind, err)
	}
	return nil
}

func (i expiryMonitoringAction) applyService(ctx context.Context, instance *rhtasv1.Tuf, serviceLabels, exporterLabels map[string]string) error {
	service, err := traits.Apply(
		corev1ac.Service(tufConstants.ExpiryMetricsName, instance.Namespace).
			WithSpec(corev1ac.ServiceSpec().
				WithSelector(exporterLabels).
				WithPorts(corev1ac.ServicePort().
					WithName(tufConstants.ExpiryMetricsPortName).
					WithProtocol(corev1.ProtocolTCP).
					WithPort(tufConstants.ExpiryMetricsPort).
					WithTargetPort(intstr.FromString(tufConstants.ExpiryMetricsPortName)))),
		traits.ControllerReference[*corev1ac.ServiceApplyConfiguration](instance, i.Client),
		traits.Labels[*corev1ac.ServiceApplyConfiguration](serviceLabels),
	)
	if err != nil {
		return fmt.Errorf("build metrics Service: %w", err)
	}

	live := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace},
	}
	if err := kubernetes.ApplyOwned(ctx, i.Client, i.apiReader, instance, live, service); err != nil {
		return fmt.Errorf("apply metrics Service: %w", err)
	}
	return nil
}

func (i expiryMonitoringAction) applyMonitor(ctx context.Context, instance *rhtasv1.Tuf, objectMeta *metav1ac.ObjectMetaApplyConfiguration, serviceLabels map[string]string) error {
	monitor, err := servicemonitor.CreateServiceMonitor(objectMeta)
	if err != nil {
		return err
	}
	if err := servicemonitor.EnsureServiceMonitorSpec(serviceLabels, servicemonitor.ServiceMonitorEndpoint(tufConstants.ExpiryMetricsPortName))(monitor); err != nil {
		return err
	}
	return i.applyMonitoringResource(ctx, instance, monitor)
}

func (i expiryMonitoringAction) applyRules(ctx context.Context, objectMeta *metav1ac.ObjectMetaApplyConfiguration, instance *rhtasv1.Tuf) error {
	metadata, err := runtime.DefaultUnstructuredConverter.ToUnstructured(objectMeta)
	if err != nil {
		return err
	}
	rule := MonitoringObject("PrometheusRule")
	rule.Object["metadata"] = metadata
	rule.Object["spec"] = map[string]any{
		"groups": []any{map[string]any{
			"name":  "rhtas-tuf-expiration",
			"rules": expiryRules(instance.Namespace, instance.Name, instance.ExpirationWarningWindow()),
		}},
	}
	return i.applyMonitoringResource(ctx, instance, rule)
}

func (i expiryMonitoringAction) applyMonitoringResource(ctx context.Context, instance *rhtasv1.Tuf, object *unstructured.Unstructured) error {
	live := MonitoringObject(object.GetKind())
	live.SetName(object.GetName())
	live.SetNamespace(object.GetNamespace())
	err := kubernetes.ApplyOwned(ctx, i.Client, i.apiReader, instance, live, client.ApplyConfigurationFromUnstructured(object))
	if meta.IsNoMatchError(err) {
		// Keep the regular discovery retry for optional APIs.
		i.Recorder.Eventf(instance, nil, corev1.EventTypeWarning, "TufExpiryMonitoringAPIMissing", "DiscoverMonitoringAPI",
			"TUF expiration alerting requires the %s API (monitoring.coreos.com/v1), which is unavailable.", object.GetKind())
		return nil
	}
	if err != nil {
		return fmt.Errorf("apply %s: %w", object.GetKind(), err)
	}
	return nil
}

const expiryHoldMinutes = 5

func expiryRules(namespace, instance string, warning time.Duration) []any {
	expirations := fmt.Sprintf("min by (namespace, %s, kind, role, component, certificate, %s) (%s{namespace=%q,%s=%q})",
		expiry.InstanceLabel, expiry.CommonNameLabel, expiry.ExpirationMetric, namespace, expiry.InstanceLabel, instance)
	collection := fmt.Sprintf("%s{namespace=%q,%s=%q}", expiry.CollectionMetric, namespace, expiry.InstanceLabel, instance)
	up := fmt.Sprintf("up{namespace=%q,service=%q}", namespace, tufConstants.ExpiryMetricsName)
	warningSeconds := strconv.FormatInt(int64(warning/time.Second), 10)
	expiryHold := strconv.Itoa(expiryHoldMinutes) + "m"
	expiryHoldSeconds := strconv.Itoa(expiryHoldMinutes * 60)
	// The certificate fingerprint alone does not say which link of a chain is
	// affected, so name the subject and keep the fingerprint as the identifier.
	const asset = "{{ if eq $labels.kind \"metadata\" }}TUF {{ $labels.role }} metadata{{ else }}{{ $labels.component }} certificate {{ with $labels.common_name }}{{ . }} {{ end }}({{ $labels.certificate }}){{ end }}"
	const remediation = "Refresh the named TUF metadata role or rotate the affected Fulcio or TSA certificate chain."
	const adminGuide = "https://docs.redhat.com/en/documentation/red_hat_trusted_artifact_signer/1.5/administer-rotate_your_certificates_and_keys"
	const monitoringGuide = "https://docs.redhat.com/en/documentation/monitoring_stack_for_red_hat_openshift/4.20/html/configuring_user_workload_monitoring/configuring-alerts-and-notifications-uwm"
	return []any{
		// The warning stays active for one hold period after the deadline so that it
		// resolves when the critical alert starts firing, without a silent gap.
		expiryRule("RHTASTUFExpiring", "warning", instance, expirations+" <= time() + "+warningSeconds+" and "+expirations+" > time() - "+expiryHoldSeconds, expiryHold,
			asset+" expires at {{ $value | humanizeTimestamp }}.", remediation, adminGuide),
		expiryRule("RHTASTUFExpired", "critical", instance, expirations+" <= time()", expiryHold,
			asset+" expired at {{ $value | humanizeTimestamp }}.", remediation, adminGuide),
		expiryRule("RHTASTUFExpirationMonitoringUnavailable", "warning", instance,
			"max by (namespace) ("+collection+") == 0 or max by (namespace) (absent("+collection+")) or max by (namespace) ("+up+") == 0", "10m",
			"TUF expiration data is unavailable.",
			"Check the TUF exporter logs and the OpenShift monitoring scrape target in namespace {{ $labels.namespace }}.", monitoringGuide),
	}
}

func expiryRule(name, severity, instance, expr, duration, summary, description, runbook string) map[string]any {
	return map[string]any{
		"alert": name,
		"expr":  expr,
		"for":   duration,
		"labels": map[string]any{
			"severity":           severity,
			expiry.InstanceLabel: instance,
		},
		"annotations": map[string]any{
			"summary":     summary,
			"description": description,
			"runbook_url": runbook,
		},
	}
}
