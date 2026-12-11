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
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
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
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())
			builder := fake.NewClientBuilder().WithScheme(scheme)
			if !monitoringAvailable {
				builder.WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
						gvk := object.GetObjectKind().GroupVersionKind()
						if gvk.Group == "monitoring.coreos.com" {
							return &meta.NoKindMatchError{GroupKind: gvk.GroupKind(), SearchedVersions: []string{gvk.Version}}
						}
						return c.Get(ctx, key, object, opts...)
					},
				})
			}
			cli := kubernetes.WithFieldManager(builder.Build(), kubernetes.FieldManager+"/tuf-controller")
			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
				Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
					{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
				}},
			}
			a := NewExpiryMonitoringAction()
			a.InjectClient(cli)
			a.InjectRecorder(events.NewFakeRecorder(10))
			g.Expect(a.CanHandle(t.Context(), instance)).To(BeTrue())
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())

			key := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryMetricsName}
			service := &corev1.Service{}
			g.Expect(cli.Get(t.Context(), key, service)).To(Succeed())
			g.Expect(service.Spec.Ports).To(HaveLen(1))
			g.Expect(service.Spec.Ports[0].TargetPort.StrVal).To(Equal(tufConstants.ExpiryMetricsPortName))
			g.Expect(metav1.IsControlledBy(service, instance)).To(BeTrue())
			if !monitoringAvailable {
				return
			}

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
	enableExpiryMonitoring(t)

	for _, tc := range []struct {
		name          string
		disable       func(*rhtasv1.Tuf)
		expectService bool
	}{
		{
			name:          "metrics disabled removes the Service and the monitoring resources",
			disable:       func(i *rhtasv1.Tuf) { i.Spec.Monitoring.Metrics.Enabled = ptr.To(false) },
			expectService: false,
		},
		{
			name:          "serviceMonitor disabled keeps the Service and removes the monitoring resources",
			disable:       func(i *rhtasv1.Tuf) { i.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(false) },
			expectService: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())
			cli := kubernetes.WithFieldManager(fake.NewClientBuilder().WithScheme(scheme).Build(), kubernetes.FieldManager+"/tuf-controller")
			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
				Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
					{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
				}},
			}
			a := NewExpiryMonitoringAction()
			a.InjectClient(cli)
			a.InjectRecorder(events.NewFakeRecorder(10))

			// Enabled by default, so the first pass creates everything.
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
			key := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryMetricsName}
			g.Expect(cli.Get(t.Context(), key, &corev1.Service{})).To(Succeed())
			for _, kind := range MonitoringKinds {
				g.Expect(cli.Get(t.Context(), key, MonitoringObject(kind))).To(Succeed(), kind+" should exist while enabled")
			}

			tc.disable(instance)
			g.Expect(a.CanHandle(t.Context(), instance)).To(BeTrue(), "the action must still run so it can clean up")
			g.Expect(a.Handle(t.Context(), instance)).To(BeNil())

			err := cli.Get(t.Context(), key, &corev1.Service{})
			if tc.expectService {
				g.Expect(err).To(Succeed())
			} else {
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the Service should be removed")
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
			a := NewExpiryMonitoringAction()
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

func TestExpiryMonitoringDisablesAlertsWhenMetricsServiceFails(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	scheme := runtime.NewScheme()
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
	a := NewExpiryMonitoringAction()
	a.InjectClient(cli)
	a.InjectRecorder(events.NewFakeRecorder(10))

	g.Expect(a.Handle(t.Context(), instance)).To(BeNil())
	g.Expect(a.NeedsRetry()).To(BeTrue(), "the metrics Service should be retried")
	for _, kind := range MonitoringKinds {
		g.Expect(apierrors.IsNotFound(cli.Get(t.Context(), key, MonitoringObject(kind)))).To(BeTrue(), kind+" should be removed")
	}
}

// TestExpiryMonitoringOptOutLeavesForeignResources covers the resources that
// opting out must not destroy: one paused so an admin can hand-tune it, one
// owned by a different instance, and one with no owner at all.
func TestExpiryMonitoringOptOutLeavesForeignResources(t *testing.T) {
	enableExpiryMonitoring(t)
	instance := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "trusted-artifact-signer", UID: "example-uid"},
		Status: rhtasv1.TufStatus{Conditions: []metav1.Condition{
			{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
		}},
	}
	other := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: instance.Namespace, UID: "other-uid"}}

	for _, tc := range []struct {
		name      string
		configure func(client.Object)
	}{
		{
			name: "paused for hand-tuning",
			configure: func(o client.Object) {
				o.SetOwnerReferences(controllerRefTo(instance))
				o.SetAnnotations(map[string]string{annotations.PausedReconciliation: "true"})
			},
		},
		{
			name:      "owned by another Tuf",
			configure: func(o client.Object) { o.SetOwnerReferences(controllerRefTo(other)) },
		},
		{
			name:      "no owner at all",
			configure: func(client.Object) {},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewWithT(t)
			scheme := runtime.NewScheme()
			g.Expect(corev1.AddToScheme(scheme)).To(Succeed())
			g.Expect(rhtasv1.AddToScheme(scheme)).To(Succeed())

			builder := fake.NewClientBuilder().WithScheme(scheme)
			service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tufConstants.ExpiryMetricsName, Namespace: instance.Namespace}}
			tc.configure(service)
			objects := make([]client.Object, 0, 1+len(MonitoringKinds))
			objects = append(objects, service)
			for _, kind := range MonitoringKinds {
				object := MonitoringObject(kind)
				object.SetName(tufConstants.ExpiryMetricsName)
				object.SetNamespace(instance.Namespace)
				tc.configure(object)
				objects = append(objects, object)
			}
			cli := kubernetes.WithFieldManager(builder.WithObjects(objects...).Build(), kubernetes.FieldManager+"/tuf-controller")

			a := NewExpiryMonitoringAction()
			a.InjectClient(cli)
			a.InjectRecorder(events.NewFakeRecorder(10))

			disabled := instance.DeepCopy()
			disabled.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
			g.Expect(a.Handle(t.Context(), disabled)).To(BeNil())

			key := client.ObjectKey{Namespace: instance.Namespace, Name: tufConstants.ExpiryMetricsName}
			g.Expect(cli.Get(t.Context(), key, &corev1.Service{})).To(Succeed(), "the Service must survive")
			for _, kind := range MonitoringKinds {
				g.Expect(cli.Get(t.Context(), key, MonitoringObject(kind))).To(Succeed(), kind+" must survive")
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

func TestTufExpiryExporterDeployment(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	instance := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "example"}}
	deployment := appsv1ac.Deployment(tufConstants.DeploymentName, instance.Namespace)
	g.Expect((deployAction{}).createTufDeployment(instance)(deployment)).To(Succeed())

	containers := deployment.Spec.Template.Spec.Containers
	g.Expect(containers).To(HaveLen(2))
	exporter := containers[1]
	g.Expect(exporter.Name).To(HaveValue(Equal(tufConstants.ExpiryMetricsName)))
	g.Expect(exporter.Image).To(HaveValue(Equal("operator:test")))
	g.Expect(exporter.Args).To(ContainElements(expiry.Command, "--instance=example"))
	g.Expect(exporter.VolumeMounts).To(HaveLen(1))
	g.Expect(exporter.VolumeMounts[0].Name).To(HaveValue(Equal(tufConstants.VolumeName)))
	g.Expect(exporter.VolumeMounts[0].ReadOnly).To(HaveValue(BeTrue()))
	g.Expect(exporter.Resources).NotTo(BeNil())
	g.Expect(exporter.Resources.Requests).NotTo(BeNil())
	g.Expect(exporter.Resources.Requests.Memory().String()).To(Equal("32Mi"))
	g.Expect(exporter.Resources.Limits).NotTo(BeNil())
	g.Expect(exporter.Resources.Limits.Memory().String()).To(Equal("128Mi"))
	g.Expect(exporter.Resources.Limits.Cpu().IsZero()).To(BeTrue())
	g.Expect(exporter.ReadinessProbe).To(BeNil(), "a sidecar probe would make TUF serving depend on monitoring")
}

func TestTufExpiryExporterDeploymentDisabled(t *testing.T) {
	enableExpiryMonitoring(t)
	g := NewWithT(t)
	instance := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "example"}}
	instance.Spec.Monitoring.Metrics.Enabled = ptr.To(false)
	deployment := appsv1ac.Deployment(tufConstants.DeploymentName, instance.Namespace)
	g.Expect((deployAction{}).createTufDeployment(instance)(deployment)).To(Succeed())

	g.Expect(deployment.Spec.Template.Spec.Containers).To(HaveLen(1), "the exporter sidecar should not be added")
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
