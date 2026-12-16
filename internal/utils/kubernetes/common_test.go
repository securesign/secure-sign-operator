package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/onsi/gomega"
	"github.com/onsi/gomega/gstruct"
	configv1 "github.com/openshift/api/config/v1"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/config"
	testAction "github.com/securesign/operator/internal/testing/action"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestCalculateHostname(t *testing.T) {
	tests := []struct {
		name     string
		template string
		svcName  string
		ns       string
		expected string
	}{
		{
			name:     "default template produces static .local hostname",
			template: "%[1]s.local",
			svcName:  "rekor-server",
			ns:       "test-ns",
			expected: "rekor-server.local",
		},
		{
			name:     "namespace-scoped template includes namespace",
			template: "%[1]s.%[2]s.127.0.0.1.nip.io",
			svcName:  "rekor-server",
			ns:       "test-ns",
			expected: "rekor-server.test-ns.127.0.0.1.nip.io",
		},
		{
			name:     "custom template with different format",
			template: "%[1]s-%[2]s.example.com",
			svcName:  "fulcio-server",
			ns:       "my-namespace",
			expected: "fulcio-server-my-namespace.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := config.IngressHostTemplate
			origOpenshift := config.Openshift
			t.Cleanup(func() {
				config.IngressHostTemplate = original
				config.Openshift = origOpenshift
			})

			config.IngressHostTemplate = tt.template
			config.Openshift = false

			result, err := CalculateHostname(context.Background(), nil, tt.svcName, tt.ns)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if result != tt.expected {
				t.Errorf("got %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestCalculateHostname_OpenShift(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(configv1.AddToScheme(scheme))

	tests := []struct {
		name     string
		domain   string
		svcName  string
		ns       string
		expected string
	}{
		{
			name:     "OpenShift hostname includes namespace and cluster domain",
			domain:   "apps.cluster.example.com",
			svcName:  "rekor-server",
			ns:       "test-ns",
			expected: "rekor-server-test-ns.apps.cluster.example.com",
		},
		{
			name:     "OpenShift hostname with different service and namespace",
			domain:   "apps.ocp.internal",
			svcName:  "fulcio-server",
			ns:       "secure-sign",
			expected: "fulcio-server-secure-sign.apps.ocp.internal",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origOpenshift := config.Openshift
			t.Cleanup(func() { config.Openshift = origOpenshift })
			config.Openshift = true

			cli := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(&configv1.Ingress{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
					Spec:       configv1.IngressSpec{Domain: tt.domain},
				}).
				Build()

			result, err := CalculateHostname(context.Background(), cli, tt.svcName, tt.ns)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if result != tt.expected {
				t.Errorf("got %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestCalculateHostname_OpenShift_MissingIngress(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(configv1.AddToScheme(scheme))

	origOpenshift := config.Openshift
	t.Cleanup(func() { config.Openshift = origOpenshift })
	config.Openshift = true

	cli := fake.NewClientBuilder().WithScheme(scheme).Build()

	_, err := CalculateHostname(context.Background(), cli, "rekor-server", "test-ns")
	if err == nil {
		t.Fatal("expected error when cluster Ingress is missing, got nil")
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	createErr := fmt.Errorf("api server unavailable")
	tests := []struct {
		name      string
		intercept interceptor.Funcs
		wantErr   error
	}{
		{
			name: "creates from the apply configuration without probing for an existing object",
			intercept: interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return fmt.Errorf("Get should never be called by Create")
				},
			},
		},
		{
			name: "client Create error is propagated",
			intercept: interceptor.Funcs{
				Create: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.CreateOption) error {
					return createErr
				},
			},
			wantErr: createErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := gomega.NewWithT(t)
			c := testAction.FakeClientBuilder().Build()
			labels := map[string]string{"foo": "bar"}
			data := map[string][]byte{"payload": {0, 255}}
			config := corev1ac.Secret("", "default").
				WithGenerateName("test-secret-").
				WithLabels(labels).
				WithImmutable(true).
				WithData(data)

			obj, err := Create(t.Context(), interceptor.NewClient(c, tt.intercept), config)
			if tt.wantErr != nil {
				g.Expect(err).To(gomega.MatchError(tt.wantErr))
				g.Expect(obj).To(gomega.BeNil())
				return
			}
			g.Expect(err).ToNot(gomega.HaveOccurred())
			g.Expect(obj.GetName()).To(gomega.HavePrefix("test-secret-"))

			secret := &v1.Secret{}
			g.Expect(c.Get(t.Context(), client.ObjectKeyFromObject(obj), secret)).To(gomega.Succeed())
			g.Expect(secret.Labels).To(gomega.Equal(labels))
			g.Expect(secret.Data).To(gomega.Equal(data))
			g.Expect(secret.Immutable).To(gomega.HaveValue(gomega.BeTrue()))
		})
	}
}
func TestApply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const manager = FieldManager + "/test-controller"
	serviceApplyConfig := func(name, ns string, port int32, labels map[string]string) *corev1ac.ServiceApplyConfiguration {
		return corev1ac.Service(name, ns).
			WithLabels(labels).
			WithSpec(corev1ac.ServiceSpec().
				WithSelector(labels).
				WithPorts(
					corev1ac.ServicePort().
						WithName("http").
						WithProtocol(v1.ProtocolTCP).
						WithPort(port).
						WithTargetPort(intstr.FromInt32(port)),
				),
			)
	}

	tests := []struct {
		name      string
		existing  []client.Object
		applyObj  *corev1ac.ServiceApplyConfiguration
		intercept interceptor.Funcs
		verify    func(gomega.Gomega, client.WithWatch, bool, error)
	}{
		{
			name:     "create: new object reports changed",
			applyObj: serviceApplyConfig("test-svc", "default", 80, map[string]string{"app": "test"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Labels).To(gomega.HaveKeyWithValue("app", "test"))
				g.Expect(svc.Spec.Ports).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Port": gomega.Equal(int32(80)),
				})))
				g.Expect(svc.ManagedFields).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Manager":   gomega.Equal(manager),
					"Operation": gomega.Equal(metav1.ManagedFieldsOperationApply),
				})))
				g.Expect(hasFieldManager(svc.ManagedFields, FieldManager)).To(gomega.BeFalse())
			},
		},
		{
			name: "update: changed spec reports changed",
			existing: []client.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "test-svc", Namespace: "default"},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)}},
					},
				},
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "test"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Spec.Ports).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Port": gomega.Equal(int32(443)),
				})))
				g.Expect(svc.ManagedFields).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Manager":   gomega.Equal(manager),
					"Operation": gomega.Equal(metav1.ManagedFieldsOperationApply),
				})))
				g.Expect(hasFieldManager(svc.ManagedFields, FieldManager)).To(gomega.BeFalse())
			},
		},
		{
			name: "pause annotation true: skip apply",
			existing: []client.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-svc",
						Namespace: "default",
						Annotations: map[string]string{
							annotations.PausedReconciliation: "true",
						},
					},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)}},
					},
				},
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "test"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeFalse())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Spec.Ports).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Port": gomega.Equal(int32(80)),
				})))
			},
		},
		{
			name: "pause annotation false: apply proceeds",
			existing: []client.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-svc",
						Namespace: "default",
						Annotations: map[string]string{
							annotations.PausedReconciliation: "false",
						},
					},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)}},
					},
				},
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "test"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Spec.Ports).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Port": gomega.Equal(int32(443)),
				})))
			},
		},
		{
			name: "force ownership: takes fields from foreign manager",
			existing: []client.Object{
				withManagedFields(&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-svc",
						Namespace: "default",
						Labels:    map[string]string{"foreign": "label"},
					},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)}},
					},
				}, "foreign-controller", metav1.ManagedFieldsOperationApply),
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "ours"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Labels).To(gomega.HaveKeyWithValue("app", "ours"))
				g.Expect(svc.Labels).To(gomega.HaveKeyWithValue("foreign", "label"))
				g.Expect(svc.Spec.Ports).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Port": gomega.Equal(int32(443)),
				})))
				g.Expect(svc.ManagedFields).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Manager":   gomega.Equal(manager),
					"Operation": gomega.Equal(metav1.ManagedFieldsOperationApply),
				})))
				g.Expect(hasFieldManager(svc.ManagedFields, FieldManager)).To(gomega.BeFalse())
			},
		},
		{
			name: "legacy CSA manager: updates owned port and prunes omitted fields",
			existing: []client.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-svc",
						Namespace: "default",
						Labels:    map[string]string{"app": "legacy", "obsolete": "remove", "external": "keep"},
						ManagedFields: []metav1.ManagedFieldsEntry{
							{
								Manager:    LegacyFieldManager,
								Operation:  metav1.ManagedFieldsOperationUpdate,
								APIVersion: "v1",
								FieldsType: "FieldsV1",
								FieldsV1:   metav1.NewFieldsV1(`{"f:metadata":{"f:labels":{"f:app":{},"f:obsolete":{}}},"f:spec":{"f:ports":{"k:{\"port\":80,\"protocol\":\"TCP\"}":{".":{},"f:name":{},"f:port":{},"f:protocol":{},"f:targetPort":{}}}}}`),
							},
							{
								Manager:    "external-controller",
								Operation:  metav1.ManagedFieldsOperationApply,
								APIVersion: "v1",
								FieldsType: "FieldsV1",
								FieldsV1:   metav1.NewFieldsV1(`{"f:metadata":{"f:labels":{"f:external":{}}},"f:spec":{"f:ports":{"k:{\"port\":9090,\"protocol\":\"TCP\"}":{".":{},"f:name":{},"f:port":{},"f:protocol":{},"f:targetPort":{}}}}}`),
							},
						},
					},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{
							{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)},
							{Name: "external", Port: 9090, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(9090)},
						},
					},
				},
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "legacy"}),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.Labels).To(gomega.Equal(map[string]string{"app": "legacy", "external": "keep"}))
				g.Expect(svc.Spec.Ports).To(gomega.ConsistOf(
					v1.ServicePort{Name: "http", Port: 443, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(443)},
					v1.ServicePort{Name: "external", Port: 9090, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(9090)},
				))
				g.Expect(svc.ManagedFields).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Manager":   gomega.Equal(manager),
					"Operation": gomega.Equal(metav1.ManagedFieldsOperationApply),
					"FieldsV1": gomega.WithTransform(func(fields *metav1.FieldsV1) (map[string]interface{}, error) {
						var decoded map[string]interface{}
						err := json.Unmarshal(fields.GetRawBytes(), &decoded)
						return decoded, err
					}, gomega.HaveKeyWithValue("f:spec", gomega.HaveKeyWithValue("f:ports", gomega.And(
						gomega.HaveKey(`k:{"port":443,"protocol":"TCP"}`),
						gomega.Not(gomega.HaveKey(`k:{"port":80,"protocol":"TCP"}`)),
						gomega.Not(gomega.HaveKey(`k:{"port":9090,"protocol":"TCP"}`)),
					)))),
				})))
				g.Expect(hasFieldManager(svc.ManagedFields, FieldManager)).To(gomega.BeFalse())
				g.Expect(hasFieldManager(svc.ManagedFields, LegacyFieldManager)).To(gomega.BeFalse(),
					"expected legacy %q to be removed after migration", LegacyFieldManager)
				g.Expect(svc.ManagedFields).To(gomega.ContainElement(gstruct.MatchFields(gstruct.IgnoreExtras, gstruct.Fields{
					"Manager":   gomega.Equal("external-controller"),
					"Operation": gomega.Equal(metav1.ManagedFieldsOperationApply),
					"FieldsV1": gomega.WithTransform(func(fields *metav1.FieldsV1) string {
						return fields.GetRawString()
					}, gomega.MatchJSON(`{"f:metadata":{"f:labels":{"f:external":{}}},"f:spec":{"f:ports":{"k:{\"port\":9090,\"protocol\":\"TCP\"}":{".":{},"f:name":{},"f:port":{},"f:protocol":{},"f:targetPort":{}}}}}`)),
				})))
			},
		},
		{
			name:     "client apply error is propagated",
			applyObj: serviceApplyConfig("test-svc", "default", 80, map[string]string{"app": "test"}),
			intercept: interceptor.Funcs{
				Apply: func(_ context.Context, _ client.WithWatch, _ runtime.ApplyConfiguration, _ ...client.ApplyOption) error {
					return fmt.Errorf("api server unavailable")
				},
			},
			verify: func(g gomega.Gomega, _ client.WithWatch, _ bool, err error) {
				g.Expect(err).To(gomega.HaveOccurred())
				g.Expect(err.Error()).To(gomega.ContainSubstring("api server unavailable"))
			},
		},
		{
			name:     "client get error is propagated",
			applyObj: serviceApplyConfig("test-svc", "default", 80, map[string]string{"app": "test"}),
			intercept: interceptor.Funcs{
				Get: func(_ context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
					return fmt.Errorf("api server unavailable")
				},
			},
			verify: func(g gomega.Gomega, _ client.WithWatch, _ bool, err error) {
				g.Expect(err).To(gomega.HaveOccurred())
				g.Expect(err.Error()).To(gomega.ContainSubstring("api server unavailable"))
			},
		},
		{
			name: "owner reference is preserved through apply",
			existing: []client.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "test-svc", Namespace: "default"},
					Spec: v1.ServiceSpec{
						Ports: []v1.ServicePort{{Name: "http", Port: 80, Protocol: v1.ProtocolTCP, TargetPort: intstr.FromInt32(80)}},
					},
				},
			},
			applyObj: serviceApplyConfig("test-svc", "default", 443, map[string]string{"app": "test"}).
				WithOwnerReferences(metav1ac.OwnerReference().
					WithAPIVersion("v1").
					WithKind("ConfigMap").
					WithName("owner").
					WithUID("owner-uid").
					WithController(true).
					WithBlockOwnerDeletion(true),
				),
			verify: func(g gomega.Gomega, cli client.WithWatch, changed bool, err error) {
				g.Expect(err).ToNot(gomega.HaveOccurred())
				g.Expect(changed).To(gomega.BeTrue())

				svc := &v1.Service{}
				g.Expect(cli.Get(ctx, types.NamespacedName{Name: "test-svc", Namespace: "default"}, svc)).To(gomega.Succeed())
				g.Expect(svc.OwnerReferences).To(gomega.HaveLen(1))
				g.Expect(svc.OwnerReferences[0].Name).To(gomega.Equal("owner"))
				g.Expect(*svc.OwnerReferences[0].Controller).To(gomega.BeTrue())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := gomega.NewWithT(t)

			builder := testAction.FakeClientBuilder().WithReturnManagedFields()
			if len(tt.existing) > 0 {
				builder = builder.WithObjects(tt.existing...)
			}
			if tt.intercept.Get != nil || tt.intercept.Apply != nil || tt.intercept.Patch != nil || tt.intercept.Create != nil {
				builder = builder.WithInterceptorFuncs(tt.intercept)
			}
			cli := builder.Build()

			live := &v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "test-svc", Namespace: "default"}}
			changed, err := Apply(ctx, WithFieldManager(cli, manager), tt.applyObj, live)

			tt.verify(g, cli, changed, err)
		})
	}
}

func TestApplyOwnedProtectsConcurrentWrites(t *testing.T) {
	const manager = FieldManager + "/test"
	key := client.ObjectKey{Namespace: "default", Name: "metrics"}
	owner := &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: "parent", UID: "parent-uid"}}
	desired := func() *corev1ac.ConfigMapApplyConfiguration {
		return corev1ac.ConfigMap(key.Name, key.Namespace).
			WithOwnerReferences(metav1ac.OwnerReference().WithAPIVersion("v1").WithKind("ConfigMap").
				WithName(owner.Name).WithUID(owner.UID).WithController(true)).
			WithData(map[string]string{"value": "managed"})
	}
	userObject := func() *v1.ConfigMap {
		return &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
			Data: map[string]string{"value": "user"}}
	}

	t.Run("a concurrent create wins", func(t *testing.T) {
		g := gomega.NewWithT(t)
		apiClient := fake.NewClientBuilder().Build()
		writer := interceptor.NewClient(apiClient, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				g.Expect(c.Create(ctx, userObject())).To(gomega.Succeed())
				return c.Create(ctx, obj, opts...)
			},
		})
		err := ApplyOwned(t.Context(), WithFieldManager(writer, manager), apiClient, owner, userObject(), desired())
		g.Expect(apierrors.IsAlreadyExists(err)).To(gomega.BeTrue(), "got %v", err)
		live := &v1.ConfigMap{}
		g.Expect(apiClient.Get(t.Context(), key, live)).To(gomega.Succeed())
		g.Expect(live.OwnerReferences).To(gomega.BeEmpty())
		g.Expect(live.Data).To(gomega.Equal(userObject().Data))
	})

	t.Run("apply rejects an ownership change after the read", func(t *testing.T) {
		g := gomega.NewWithT(t)
		owned := userObject()
		owned.UID = "owned-uid"
		owned.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(owner, v1.SchemeGroupVersion.WithKind("ConfigMap"))}
		apiClient := fake.NewClientBuilder().WithObjects(owned).WithGlobalResourceVersionCounter().Build()
		writer := interceptor.NewClient(apiClient, interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				existing := &v1.ConfigMap{}
				g.Expect(c.Get(ctx, key, existing)).To(gomega.Succeed())
				patch, ok := obj.(metav1.Object)
				g.Expect(ok).To(gomega.BeTrue())
				g.Expect(patch.GetUID()).To(gomega.Equal(existing.UID))
				g.Expect(patch.GetResourceVersion()).To(gomega.Equal(existing.ResourceVersion))
				existing.OwnerReferences = nil
				existing.Data = userObject().Data
				g.Expect(c.Update(ctx, existing)).To(gomega.Succeed())
				return c.Apply(ctx, obj, opts...)
			},
		})
		err := ApplyOwned(t.Context(), WithFieldManager(writer, manager), apiClient, owner, userObject(), desired())
		g.Expect(apierrors.IsConflict(err)).To(gomega.BeTrue(), "got %v", err)
		live := &v1.ConfigMap{}
		g.Expect(apiClient.Get(t.Context(), key, live)).To(gomega.Succeed())
		g.Expect(live.OwnerReferences).To(gomega.BeEmpty())
		g.Expect(live.Data).To(gomega.Equal(userObject().Data))
	})

	t.Run("apply can prune fields from the initial create", func(t *testing.T) {
		g := gomega.NewWithT(t)
		apiClient := fake.NewClientBuilder().WithReturnManagedFields().Build()
		cli := WithFieldManager(apiClient, manager)
		g.Expect(ApplyOwned(t.Context(), cli, apiClient, owner, userObject(), desired())).To(gomega.Succeed())
		next := desired()
		next.Data = map[string]string{"other": "managed"}
		g.Expect(ApplyOwned(t.Context(), cli, apiClient, owner, userObject(), next)).To(gomega.Succeed())
		live := &v1.ConfigMap{}
		g.Expect(apiClient.Get(t.Context(), key, live)).To(gomega.Succeed())
		g.Expect(live.Data).To(gomega.Equal(next.Data))
		g.Expect(metav1.IsControlledBy(live, owner)).To(gomega.BeTrue())
	})
}

func hasFieldManager(managedFields []metav1.ManagedFieldsEntry, manager string) bool {
	for _, mf := range managedFields {
		if mf.Manager == manager {
			return true
		}
	}
	return false
}

func withManagedFields(obj *v1.Service, manager string, op metav1.ManagedFieldsOperationType) *v1.Service {
	fieldsJSON, _ := json.Marshal(map[string]interface{}{
		"f:metadata": map[string]interface{}{
			"f:labels": map[string]interface{}{},
		},
		"f:spec": map[string]interface{}{
			"f:ports": map[string]interface{}{},
		},
	})
	fv1 := metav1.NewFieldsV1(string(fieldsJSON))
	obj.ManagedFields = []metav1.ManagedFieldsEntry{
		{
			Manager:    manager,
			Operation:  op,
			APIVersion: "v1",
			FieldsType: "FieldsV1",
			FieldsV1:   fv1,
		},
	}
	return obj
}
