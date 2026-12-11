package actions

import (
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/config"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/expiry"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/state"
	"github.com/securesign/operator/internal/utils/kubernetes"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestExpiryMonitoringAction(t *testing.T) {
	enableExpiryMonitoring(t)
	for _, monitoringAvailable := range []bool{true, false} {
		name := "monitoring APIs available"
		if !monitoringAvailable {
			name = "monitoring APIs absent"
		}
		t.Run(name, func(t *testing.T) {
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())
			builder := fake.NewClientBuilder().WithScheme(scheme)
			missingAPIs := !monitoringAvailable
			if !monitoringAvailable {
				builder.WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
						gvk := object.GetObjectKind().GroupVersionKind()
						if missingAPIs && gvk.Group == "monitoring.coreos.com" {
							return &meta.NoKindMatchError{GroupKind: gvk.GroupKind(), SearchedVersions: []string{gvk.Version}}
						}
						return c.Get(ctx, key, object, opts...)
					},
				})
			}
			cli := kubernetes.WithFieldManager(builder.Build(), kubernetes.FieldManager+"/tuf-controller")
			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
				Spec:       rhtasv1.TufSpec{Port: 8888},
				Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
					{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
				}},
			}
			a := NewExpiryMonitoringAction(cli)
			a.InjectClient(cli)
			recorder := events.NewFakeRecorder(10)
			a.InjectRecorder(recorder)
			g.Expect(a.CanHandle(t.Context(), instance)).To(BeTrue())
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			g.Expect(a.NeedsRetry()).To(BeFalse())
			if missingAPIs {
				for _, kind := range MonitoringKinds {
					g.Expect(recorder.Events).To(Receive(And(
						ContainSubstring("Warning TufExpiryMonitoringAPIMissing"),
						ContainSubstring(kind+" API (monitoring.coreos.com/v1)"))))
				}
				disabled := instance.DeepCopy()
				disabled.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(false)
				g.Expect(a.Handle(t.Context(), disabled)).To(BeNil())
				g.Expect(a.NeedsRetry()).To(BeFalse())
			}
			g.Expect(recorder.Events).To(BeEmpty())

			key := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryMetricsName}
			service := &corev1.Service{}
			g.Expect(cli.Get(t.Context(), key, service)).To(Succeed())
			g.Expect(service.Spec.Ports).To(HaveLen(1))
			g.Expect(service.Spec.Ports[0].TargetPort.StrVal).To(Equal(tufConstants.ExpiryMetricsPortName))
			g.Expect(metav1.IsControlledBy(service, instance)).To(BeTrue())

			deployment := &appsv1.Deployment{}
			exporterKey := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryExporterName}
			g.Expect(cli.Get(t.Context(), exporterKey, deployment)).To(Succeed())
			g.Expect(metav1.IsControlledBy(deployment, instance)).To(BeTrue())
			g.Expect(service.Spec.Selector).To(Equal(deployment.Spec.Template.Labels))
			g.Expect(deployment.Spec.Selector.MatchLabels).To(Equal(deployment.Spec.Template.Labels))
			podSpec := deployment.Spec.Template.Spec
			g.Expect(podSpec.Volumes).To(BeEmpty())
			g.Expect(podSpec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
			g.Expect(podSpec.Containers).To(HaveLen(1))
			exporter := podSpec.Containers[0]
			g.Expect(exporter.Name).To(Equal(tufConstants.ExpiryExporterName))
			g.Expect(exporter.Image).To(Equal("operator:test"))
			g.Expect(exporter.Args).To(ContainElements(expiry.Command, "--instance=example",
				"--repository-url=http://tuf.trusted-artifact-signer.svc:8888"))
			g.Expect(exporter.VolumeMounts).To(BeEmpty())
			g.Expect(exporter.Resources.Requests.Memory()).To(HaveValue(Equal(resource.MustParse("32Mi"))))
			g.Expect(exporter.Resources.Limits.Memory()).To(HaveValue(Equal(resource.MustParse("128Mi"))))
			g.Expect(exporter.Resources.Limits.Cpu().IsZero()).To(BeTrue())

			missingAPIs = false
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			g.Expect(a.NeedsRetry()).To(BeFalse())
			g.Expect(recorder.Events).To(BeEmpty())

			monitor := MonitoringObject("ServiceMonitor")
			g.Expect(cli.Get(t.Context(), key, monitor)).To(Succeed())
			g.Expect(metav1.IsControlledBy(monitor, instance)).To(BeTrue())
			selector, found, err := unstructured.NestedStringMap(monitor.Object, "spec", "selector", "matchLabels")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(found).To(BeTrue())
			g.Expect(selector).To(Equal(service.GetLabels()))

			rule := MonitoringObject("PrometheusRule")
			g.Expect(cli.Get(t.Context(), key, rule)).To(Succeed())
			g.Expect(metav1.IsControlledBy(rule, instance)).To(BeTrue())
			groups, found, err := unstructured.NestedSlice(rule.Object, "spec", "groups")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(found).To(BeTrue())
			g.Expect(groups).To(HaveLen(1))
			g.Expect(groups[0]).To(HaveKeyWithValue("rules", HaveLen(3)))
		})
	}
}

// TestExpiryMonitoringSwitches checks that disabling monitoring on an instance
// removes what an earlier generation created.
func TestExpiryMonitoringSwitches(t *testing.T) {
	for _, tc := range []struct {
		name          string
		disable       func(*rhtasv1.Tuf)
		expectMetrics bool
	}{
		{
			name:          "metrics disabled removes the exporter and the monitoring resources",
			disable:       func(i *rhtasv1.Tuf) { i.Spec.Monitoring.Metrics.Enabled = ptr.To(false) },
			expectMetrics: false,
		},
		{
			name:          "serviceMonitor disabled keeps the exporter and removes the alerting resources",
			disable:       func(i *rhtasv1.Tuf) { i.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(false) },
			expectMetrics: true,
		},
		{
			name:    "removing the exporter image removes the exporter and the monitoring resources",
			disable: func(*rhtasv1.Tuf) { images.Registry.Set(images.TufExpiryExporter, "") },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableExpiryMonitoring(t)
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())
			cli := kubernetes.WithFieldManager(fake.NewClientBuilder().WithScheme(scheme).Build(), kubernetes.FieldManager+"/tuf-controller")
			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
				Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
					{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
				}},
			}
			a := NewExpiryMonitoringAction(cli)
			a.InjectClient(cli)
			a.InjectRecorder(events.NewFakeRecorder(10))

			// Enabled by default, so the first pass creates everything.
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			key := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryMetricsName}
			exporterKey := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryExporterName}
			g.Expect(cli.Get(t.Context(), key, &corev1.Service{})).To(Succeed())
			g.Expect(cli.Get(t.Context(), exporterKey, &appsv1.Deployment{})).To(Succeed())
			for _, kind := range MonitoringKinds {
				g.Expect(cli.Get(t.Context(), key, MonitoringObject(kind))).To(Succeed(), kind+" should exist while enabled")
			}

			tc.disable(instance)
			g.Expect(a.CanHandle(t.Context(), instance)).To(BeTrue(), "the action must still run so it can clean up")
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())

			err := cli.Get(t.Context(), key, &corev1.Service{})
			exporterErr := cli.Get(t.Context(), exporterKey, &appsv1.Deployment{})
			if tc.expectMetrics {
				g.Expect(err).To(Succeed())
				g.Expect(exporterErr).To(Succeed())
			} else {
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the Service should be removed")
				g.Expect(apierrors.IsNotFound(exporterErr)).To(BeTrue(), "the exporter Deployment should be removed")
			}
			for _, kind := range MonitoringKinds {
				g.Expect(apierrors.IsNotFound(cli.Get(t.Context(), key, MonitoringObject(kind)))).
					To(BeTrue(), kind+" should be removed")
			}
		})
	}
}

func TestExpiryMonitoringRetriesOptOutCleanup(t *testing.T) {
	enableExpiryMonitoring(t)
	key := client.ObjectKey{Namespace: "trusted-artifact-signer", Name: tufConstants.ExpiryMetricsName}
	for _, deleteError := range []error{
		apierrors.NewServiceUnavailable("temporary API error"),
		apierrors.NewConflict(schema.GroupResource{Group: "monitoring.coreos.com", Resource: "prometheusrules"},
			key.Name, errors.New("delete precondition failed")),
	} {
		t.Run(string(apierrors.ReasonForError(deleteError)), func(t *testing.T) {
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())

			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: key.Namespace, UID: "example-uid"},
				Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
					{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				}},
			}
			instance.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
			rule := MonitoringObject("PrometheusRule")
			rule.SetName(key.Name)
			rule.SetNamespace(key.Namespace)
			rule.SetOwnerReferences(controllerRefTo(instance))

			deletions := 0
			fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rule).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					deletions++
					if deletions == 1 {
						return deleteError
					}
					return c.Delete(ctx, obj, opts...)
				},
			}).Build()
			cli := kubernetes.WithFieldManager(fakeClient, kubernetes.FieldManager+"/tuf-controller")
			recorder := events.NewFakeRecorder(10)
			a := NewExpiryMonitoringAction(cli)
			a.InjectClient(cli)
			a.InjectRecorder(recorder)

			g.Expect(a.CanHandle(t.Context(), instance)).To(BeTrue())
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil(), "serving actions should continue")
			g.Expect(a.NeedsRetry()).To(BeTrue())
			g.Expect(recorder.Events).To(Receive(ContainSubstring("TufExpiryMonitoringFailed")))
			g.Expect(cli.Get(t.Context(), key, MonitoringObject("PrometheusRule"))).To(Succeed())

			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			g.Expect(a.NeedsRetry()).To(BeFalse())
			g.Expect(apierrors.IsNotFound(cli.Get(t.Context(), key, MonitoringObject("PrometheusRule")))).To(BeTrue())
		})
	}
}

func TestExpiryMonitoringInstallsAlertsWhenMetricsServiceCannotBeCreated(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	scheme := runtime.NewScheme()
	g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
	g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
	g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())

	instance := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
		Spec:       rhtasv1.TufSpec{Port: 8080},
	}
	key := client.ObjectKey{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace}
	apiClient := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if obj.GetObjectKind().GroupVersionKind().Kind == "Service" && client.ObjectKeyFromObject(obj) == key {
				return apierrors.NewServiceUnavailable("test metrics Service create failure")
			}
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
	recorder := events.NewFakeRecorder(10)
	a := NewExpiryMonitoringAction(apiClient)
	a.InjectClient(kubernetes.WithFieldManager(apiClient, kubernetes.FieldManager+"/tuf-controller"))
	a.InjectRecorder(recorder)

	g.Expect(a.Handle(t.Context(), instance)).To(BeNil(), "serving actions should continue")
	g.Expect(a.NeedsRetry()).To(BeTrue())
	g.Expect(recorder.Events).To(Receive(And(
		ContainSubstring("TufExpiryMonitoringFailed"), ContainSubstring("test metrics Service create failure"))))
	g.Expect(apierrors.IsNotFound(apiClient.Get(t.Context(), key, &corev1.Service{}))).To(BeTrue())
	g.Expect(apiClient.Get(t.Context(), key, MonitoringObject("ServiceMonitor"))).To(Succeed())
	g.Expect(apiClient.Get(t.Context(), key, MonitoringObject("PrometheusRule"))).To(Succeed())
}

func TestExpiryMonitoringDisablesAlertsWhenMetricsServiceFails(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	scheme := runtime.NewScheme()
	g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
	g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
	g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())

	instance := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
	}
	instance.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(false)
	key := client.ObjectKey{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace}
	objects := make([]client.Object, 0, len(MonitoringKinds))
	for _, kind := range MonitoringKinds {
		object := MonitoringObject(kind)
		object.SetName(key.Name)
		object.SetNamespace(key.Namespace)
		object.SetOwnerReferences(controllerRefTo(instance))
		objects = append(objects, object)
	}
	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, name client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, isService := obj.(*corev1.Service); isService && name == key {
				return apierrors.NewServiceUnavailable("temporary metrics Service read failure")
			}
			return c.Get(ctx, name, obj, opts...)
		},
	}).Build()
	cli := kubernetes.WithFieldManager(fakeClient, kubernetes.FieldManager+"/tuf-controller")
	a := NewExpiryMonitoringAction(cli)
	a.InjectClient(cli)
	a.InjectRecorder(events.NewFakeRecorder(10))

	g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
	g.Expect(a.NeedsRetry()).To(BeTrue(), "the metrics Service should be retried")
	for _, kind := range MonitoringKinds {
		g.Expect(apierrors.IsNotFound(cli.Get(t.Context(), key, MonitoringObject(kind)))).To(BeTrue(), kind+" should be removed")
	}
}

func TestExpiryMonitoringPreservesExistingResources(t *testing.T) {
	enableExpiryMonitoring(t)
	instance := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
		Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
			{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
		}},
	}
	other := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: instance.Namespace, UID: "other-uid"}}

	for _, tc := range []struct {
		name        string
		configure   func(client.Object)
		wantWarning bool
	}{
		{
			name: "paused for hand-tuning",
			configure: func(o client.Object) {
				o.SetOwnerReferences(controllerRefTo(instance))
				o.SetAnnotations(map[string]string{annotations.PausedReconciliation: "true"})
			},
		},
		{
			name:        "owned by another Tuf",
			configure:   func(o client.Object) { o.SetOwnerReferences(controllerRefTo(other)) },
			wantWarning: true,
		},
		{
			name:        "no owner at all",
			configure:   func(client.Object) {},
			wantWarning: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())

			builder := fake.NewClientBuilder().WithScheme(scheme)
			service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace}}
			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryExporterName, Namespace: instance.Namespace}}
			tc.configure(service)
			tc.configure(deployment)
			objects := make([]client.Object, 0, 2+len(MonitoringKinds))
			objects = append(objects, service, deployment)
			for _, kind := range MonitoringKinds {
				object := MonitoringObject(kind)
				object.SetName(tufConstants.ExpiryMetricsName)
				object.SetNamespace(instance.Namespace)
				tc.configure(object)
				objects = append(objects, object)
			}
			apiClient := builder.WithObjects(objects...).Build()
			for _, object := range objects {
				g.Expect(apiClient.Get(t.Context(), client.ObjectKeyFromObject(object), object)).To(Succeed())
			}
			// A label-filtered cache can miss user-created objects entirely.
			writer := interceptor.NewClient(apiClient, interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					t.Error("ownership checks must use the live API reader")
					return apierrors.NewServiceUnavailable("test cache")
				},
			})
			cli := kubernetes.WithFieldManager(writer, kubernetes.FieldManager+"/tuf-controller")

			recorder := events.NewFakeRecorder(10)
			a := NewExpiryMonitoringAction(apiClient)
			a.InjectClient(cli)
			a.InjectRecorder(recorder)

			// Upgrading can enable monitoring by default before the user opts out.
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			g.Expect(a.NeedsRetry()).To(Equal(tc.wantWarning))
			if tc.wantWarning {
				g.Expect(recorder.Events).To(Receive(ContainSubstring("TufExpiryMonitoringFailed")))
			}
			for _, original := range objects {
				live := original.DeepCopyObject().(client.Object)
				g.Expect(apiClient.Get(t.Context(), client.ObjectKeyFromObject(original), live)).To(Succeed())
				g.Expect(live).To(Equal(original), "%T should be preserved during enablement", original)
			}

			disabled := instance.DeepCopy()
			disabled.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
			g.Expect(a.Handle(t.Context(), disabled)).To(BeNil())

			g.Expect(a.NeedsRetry()).To(BeFalse())
			for _, original := range objects {
				live := original.DeepCopyObject().(client.Object)
				g.Expect(apiClient.Get(t.Context(), client.ObjectKeyFromObject(original), live)).To(Succeed())
				g.Expect(live).To(Equal(original), "%T should be preserved during opt-out", original)
			}
		})
	}
}

func controllerRefTo(owner *rhtasv1.Tuf) []metav1.OwnerReference {
	return []metav1.OwnerReference{{
		APIVersion: rhtasv1.GroupVersion.String(), Kind: "Tuf",
		Name: owner.Name, UID: owner.UID, Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
	}}
}

func TestExpiryRules(t *testing.T) {
	g := NewWithT(t)

	rules := expiryRules("trusted-artifact-signer", "example", 48*time.Hour)
	g.Expect(rules).To(HaveLen(3))
	warning, ok := rules[0].(map[string]any)
	g.Expect(ok).To(BeTrue())
	expr, ok := warning["expr"].(string)
	g.Expect(ok).To(BeTrue())

	g.Expect(expr).To(ContainSubstring("time() + 172800"), "the configured window should reach the expression")
	g.Expect(expr).To(ContainSubstring("time() - 300"), "the warning should overlap the critical hold")
	g.Expect(warning["for"]).To(Equal("5m"))
	g.Expect(rules[1].(map[string]any)["for"]).To(Equal("5m"))
	g.Expect(expr).To(ContainSubstring(expiry.CommonNameLabel),
		"the subject must survive aggregation or the alert cannot name the certificate")

	summary, ok := warning["annotations"].(map[string]any)["summary"].(string)
	g.Expect(ok).To(BeTrue())
	g.Expect(summary).To(ContainSubstring("$labels.common_name"))

	// The default matches the console's "expiring" threshold.
	defaults := expiryRules("trusted-artifact-signer", "example", rhtasv1.DefaultExpirationWarning)
	g.Expect(defaults[0].(map[string]any)["expr"]).To(ContainSubstring("time() + 2592000"))
}

func TestExpirationWarningWindow(t *testing.T) {
	g := NewWithT(t)
	instance := &rhtasv1.Tuf{}
	g.Expect(instance.ExpirationWarningWindow()).To(Equal(rhtasv1.DefaultExpirationWarning), "unset means the default")
	g.Expect(instance.ExpiryMetricsEnabled()).To(BeTrue(), "monitoring ships enabled")
	g.Expect(instance.ExpiryAlertingEnabled()).To(BeTrue(), "alerting ships enabled")

	instance.Spec.Monitoring.ExpirationWarning = &metav1.Duration{Duration: 72 * time.Hour}
	g.Expect(instance.ExpirationWarningWindow()).To(Equal(72 * time.Hour))

	instance.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
	g.Expect(instance.ExpiryAlertingEnabled()).To(BeFalse(), "alerting needs the exporter")
}

func TestTufServingDeploymentIsIndependentOfExpiryMonitoring(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	instance := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "example"}}
	enabled := appsv1ac.Deployment(tufConstants.DeploymentName, instance.Namespace)
	g.Expect((deployAction{}).createTufDeployment(instance)(enabled)).To(Succeed())
	g.Expect(enabled.Spec.Template.Spec.Containers).To(HaveLen(1))
	g.Expect(enabled.Spec.Template.Spec.Containers[0].Name).To(HaveValue(Equal(tufConstants.ContainerName)))

	instance.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
	disabled := appsv1ac.Deployment(tufConstants.DeploymentName, instance.Namespace)
	g.Expect((deployAction{}).createTufDeployment(instance)(disabled)).To(Succeed())
	g.Expect(disabled.Spec.Template).To(Equal(enabled.Spec.Template))

	scheme := runtime.NewScheme()
	g.Expect(appsv1.AddToScheme(scheme)).To(Succeed())
	cli := kubernetes.WithFieldManager(fake.NewClientBuilder().WithScheme(scheme).Build(), kubernetes.FieldManager+"/tuf-controller")
	legacy := appsv1ac.Deployment(tufConstants.DeploymentName, instance.Namespace)
	g.Expect((deployAction{}).createTufDeployment(instance)(legacy)).To(Succeed())
	legacy.Spec.Template.Spec.WithContainers(corev1ac.Container().
		WithName(tufConstants.ExpiryMetricsName).WithImage("operator:legacy"))
	g.Expect(cli.Apply(t.Context(), legacy, client.ForceOwnership)).To(Succeed())

	g.Expect(cli.Apply(t.Context(), enabled, client.ForceOwnership)).To(Succeed())
	live := &appsv1.Deployment{}
	g.Expect(cli.Get(t.Context(), client.ObjectKey{Name: tufConstants.DeploymentName, Namespace: instance.Namespace}, live)).To(Succeed())
	g.Expect(live.Spec.Template.Spec.Containers).To(HaveLen(1), "upgrading should remove the old sidecar")
	g.Expect(live.Spec.Template.Spec.Containers[0].Name).To(Equal(tufConstants.ContainerName))
}

func enableExpiryMonitoring(t *testing.T) {
	t.Helper()
	openshift := config.Openshift
	image := images.Registry.Get(images.TufExpiryExporter)
	t.Cleanup(func() {
		config.Openshift = openshift
		images.Registry.Set(images.TufExpiryExporter, image)
	})
	config.Openshift = true
	images.Registry.Set(images.TufExpiryExporter, "operator:test")
}
