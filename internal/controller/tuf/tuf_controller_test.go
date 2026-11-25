/*
Copyright 2023.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package tuf

import (
	"context"
	_ "embed"
	"reflect"
	"time"

	"github.com/securesign/operator/internal/apis"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	k8sTest "github.com/securesign/operator/internal/testing/kubernetes"
	"github.com/securesign/operator/internal/utils/kubernetes"
	apilabels "k8s.io/apimachinery/pkg/labels"

	rhtasv1 "github.com/securesign/operator/api/v1"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

//go:embed testdata/public_key.pem
var tufTestPublicKeyPEM string

var _ = Describe("TUF controller", func() {
	Context("TUF controller test", func() {

		const (
			TufName      = "test-tuf"
			TufNamespace = "controller"
		)

		namespace := &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: TufNamespace,
			},
		}

		typeNamespaceName := types.NamespacedName{Name: TufName, Namespace: TufNamespace}
		tuf := &rhtasv1.Tuf{}

		BeforeEach(func(ctx SpecContext) {
			By("Creating the Namespace to perform the tests")
			err := suite.Client().Create(ctx, namespace)
			Expect(err).To(Not(HaveOccurred()))
		})

		AfterEach(func(ctx SpecContext) {
			By("removing the custom resource for the Kind Tuf")
			found := &rhtasv1.Tuf{}
			err := suite.Client().Get(ctx, typeNamespaceName, found)
			Expect(err).To(Not(HaveOccurred()))

			Eventually(func(ctx context.Context) error {
				return suite.Client().Delete(ctx, found)
			}, 2*time.Minute, time.Second).WithContext(ctx).Should(Succeed())

			// TODO(user): Attention if you improve this code by adding other context test you MUST
			// be aware of the current delete namespace limitations.
			// More info: https://book.kubebuilder.io/reference/envtest.html#testing-considerations
			By("Deleting the Namespace to perform the tests")
			_ = suite.Client().Delete(ctx, namespace)
		})

		It("should successfully reconcile a custom resource for Tuf", func(ctx SpecContext) {
			By("creating the custom resource for the Kind Tuf")
			err := suite.Client().Get(ctx, typeNamespaceName, tuf)
			if err != nil && errors.IsNotFound(err) {
				// Let's mock our custom resource at the same way that we would
				// apply on the cluster the manifest under config/samples
				tuf := &rhtasv1.Tuf{
					ObjectMeta: metav1.ObjectMeta{
						Name:      TufName,
						Namespace: TufNamespace,
					},
					Spec: rhtasv1.TufSpec{
						Ingress: rhtasv1.Ingress{
							Host:    "tuf.localhost",
							Enabled: ptr.To(true),
						},
						Port:             8181,
						RootKeySecretRef: &rhtasv1.LocalObjectReference{Name: "tuf-root-keys"},
						// Fulcio via secretRef + URL, Rekor/CTlog via explicit refs.
						// Component readiness no longer gates Creating; trust-root sync
						// runs after Ready via TrustRootSynced.
						Fulcio: []rhtasv1.TrustRootBindingWithOIDC{
							{
								TrustRootBinding: rhtasv1.TrustRootBinding{
									ServiceReference: rhtasv1.ServiceReference{
										URL: "https://fulcio.example.com",
									},
									SecretRef: &rhtasv1.SecretKeySelector{
										LocalObjectReference: rhtasv1.LocalObjectReference{
											Name: "fulcio-pub-key",
										},
										Key: "cert",
									},
									TargetName: rhtasv1.TufKeyFulcio,
								},
							},
						},
						Rekor: []rhtasv1.TrustRootBinding{
							{
								ServiceReference: rhtasv1.ServiceReference{
									Ref: &rhtasv1.ServiceReferenceRef{Name: "rekor-test", Namespace: TufNamespace},
								},
								TargetName: rhtasv1.TufKeyRekor,
							},
						},
						Ctlog: []rhtasv1.TrustRootBinding{
							{
								ServiceReference: rhtasv1.ServiceReference{
									Ref: &rhtasv1.ServiceReferenceRef{Name: "ctlog-test", Namespace: TufNamespace},
								},
								TargetName: rhtasv1.TufKeyCTFE,
							},
						},
					},
				}
				Expect(suite.Client().Create(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "fulcio-pub-key", Namespace: TufNamespace},
					Data:       map[string][]byte{"cert": []byte(tufTestPublicKeyPEM)},
				})).To(Succeed())

				err = suite.Client().Create(ctx, tuf)
				Expect(err).To(Not(HaveOccurred()))
			}

			By("Checking if the custom resource was successfully created")
			Eventually(func(ctx context.Context) error {
				found := &rhtasv1.Tuf{}
				return suite.Client().Get(ctx, typeNamespaceName, found)
			}).WithContext(ctx).Should(Succeed())

			By("Status conditions are initialized")
			Eventually(func(g Gomega, ctx context.Context) bool {
				found := &rhtasv1.Tuf{}
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				return meta.IsStatusConditionPresentAndEqual(found.Status.Conditions, constants.ReadyCondition, metav1.ConditionFalse)
			}).WithContext(ctx).Should(BeTrue())

			By("Waiting until Tuf init job is created")
			found := &rhtasv1.Tuf{}
			Eventually(func(g Gomega, ctx context.Context) string {
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				return found.Status.PvcName
			}).WithContext(ctx).ShouldNot(BeEmpty())

			initJobList := &batchv1.JobList{}
			Eventually(func(ctx context.Context) []batchv1.Job {
				jobLabels := labels.ForResource(tufConstants.ComponentName, tufConstants.InitJobName, TufName, found.Status.PvcName)
				selector := apilabels.SelectorFromSet(jobLabels)
				Expect(kubernetes.FindByLabelSelector(ctx, suite.Client(), initJobList, TufNamespace, selector.String())).To(Succeed())
				return initJobList.Items
			}).WithContext(ctx).Should(HaveLen(1))

			By("Move to Job to completed")
			// Workaround to succeed condition for Ready phase
			initJob := &initJobList.Items[0]
			initJob.Status.Conditions = []batchv1.JobCondition{
				{Status: corev1.ConditionTrue, Type: batchv1.JobComplete, Reason: state.Ready.String()},
				{Status: corev1.ConditionTrue, Type: batchv1.JobSuccessCriteriaMet, Reason: state.Ready.String()},
			}
			now := metav1.Now()
			initJob.Status.StartTime = &now
			initJob.Status.CompletionTime = &now

			Expect(suite.Client().Status().Update(ctx, initJob)).Should(Succeed())

			By("Repository condition gets ready")
			Eventually(func(g Gomega, ctx context.Context) bool {
				found := &rhtasv1.Tuf{}
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				return meta.IsStatusConditionTrue(found.Status.Conditions, tufConstants.RepositoryCondition)
			}).WithContext(ctx).Should(BeTrue())

			By("Waiting until Tuf instance is Initialization")
			Eventually(func(g Gomega, ctx context.Context) string {
				found := &rhtasv1.Tuf{}
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				cond := meta.FindStatusCondition(found.Status.Conditions, constants.ReadyCondition)
				g.Expect(cond).ToNot(BeNil())
				return cond.Reason
			}).WithContext(ctx).Should(Equal(state.Initialize.String()))

			deployment := &appsv1.Deployment{}
			By("Checking if Deployment was successfully created in the reconciliation")
			Eventually(func(ctx context.Context) error {
				return suite.Client().Get(ctx, types.NamespacedName{Name: tufConstants.DeploymentName, Namespace: TufNamespace}, deployment)
			}).WithContext(ctx).Should(Succeed())

			By("Move to Ready phase")
			// Workaround to succeed condition for Ready phase
			Expect(k8sTest.SetDeploymentToReady(ctx, suite.Client(), deployment)).To(Succeed())

			By("Waiting until Tuf instance is Ready")
			Eventually(func(g Gomega, ctx context.Context) bool {
				found := &rhtasv1.Tuf{}
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				return meta.IsStatusConditionTrue(found.Status.Conditions, constants.ReadyCondition)
			}).WithContext(ctx).Should(BeTrue())

			By("Checking if Service was successfully created in the reconciliation")
			service := &corev1.Service{}
			Eventually(func(ctx context.Context) error {
				return suite.Client().Get(ctx, types.NamespacedName{Name: tufConstants.DeploymentName, Namespace: TufNamespace}, service)
			}).WithContext(ctx).Should(Succeed())
			Expect(service.Spec.Ports[0].Port).Should(Equal(int32(8181)))

			By("Checking if Ingress was successfully created in the reconciliation")
			ingress := &v1.Ingress{}
			Eventually(func(ctx context.Context) error {
				return suite.Client().Get(ctx, types.NamespacedName{Name: tufConstants.DeploymentName, Namespace: TufNamespace}, ingress)
			}).WithContext(ctx).Should(Succeed())
			Expect(ingress.Spec.Rules[0].Host).Should(Equal("tuf.localhost"))
			Expect(ingress.Spec.Rules[0].IngressRuleValue.HTTP.Paths[0].Backend.Service.Name).Should(Equal(service.Name))
			Expect(ingress.Spec.Rules[0].IngressRuleValue.HTTP.Paths[0].Backend.Service.Port.Name).Should(Equal(tufConstants.PortName))

			By("Creating component CRs referenced by the Tuf bindings")
			componentObjects := []apis.AddressableConditionAware{
				&rhtasv1.CTlog{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "ctlog-test",
						Namespace: typeNamespaceName.Namespace,
					},
					Spec: rhtasv1.CTlogSpec{
						Logs: []rhtasv1.CTLogConfig{
							{
								Prefix: "log",
								Active: ptr.To(true),
								Signer: &rhtasv1.CTlogSigner{Type: "file"},
							},
						},
					},
				},
				&rhtasv1.Fulcio{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fulcio-test",
						Namespace: typeNamespaceName.Namespace,
					},
					Spec: rhtasv1.FulcioSpec{
						Config: rhtasv1.FulcioConfig{
							OIDCIssuers: []rhtasv1.OIDCIssuer{
								{
									ClientID: "test",
									Issuer:   "test",
									Type:     "email",
								},
							},
						},
						Signer: rhtasv1.FulcioSigner{
							Type: "file",
							CertificateChain: rhtasv1.FulcioCertificateChain{
								CommonName:        "test",
								OrganizationName:  "test",
								OrganizationEmail: "test@test.com",
							},
						},
					},
				},
				&rhtasv1.Rekor{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "rekor-test",
						Namespace: typeNamespaceName.Namespace,
					},
				},
			}
			for _, component := range componentObjects {
				Expect(suite.Client().Create(ctx, component)).To(Succeed())
			}

			By("Marking Ctlog and the referenced Fulcio/Rekor instances Ready")
			for _, component := range componentObjects {
				switch c := component.(type) {
				case *rhtasv1.CTlog:
					Expect(setStatusURL(c, "https://ctlog.example.com")).To(BeTrue())
					c.Status.Logs = []rhtasv1.CTlogLogStatus{
						{
							Prefix:    "test-log",
							Active:    true,
							PublicKey: tufTestPublicKeyPEM,
						},
					}
				case *rhtasv1.Fulcio:
					Expect(setStatusURL(c, "https://fulcio.example.com")).To(BeTrue())
				case *rhtasv1.Rekor:
					Expect(setStatusURL(c, "https://rekor.example.com")).To(BeTrue())
					c.Status.PublicKey = tufTestPublicKeyPEM
				}
				component.SetCondition(metav1.Condition{
					Type:    constants.ReadyCondition,
					Status:  metav1.ConditionTrue,
					Reason:  state.Ready.String(),
					Message: "Component is ready",
				})
				Expect(suite.Client().Status().Update(ctx, component)).To(Succeed())
			}

			By("Trust-root sync starts once Ready and components resolve")
			Eventually(func(g Gomega, ctx context.Context) string {
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				cond := meta.FindStatusCondition(found.Status.Conditions, tufConstants.TrustRootSynced)
				g.Expect(cond).Should(Not(BeNil()))
				return cond.Reason
			}).WithContext(ctx).Should(Equal(tufConstants.SyncInProgress))

			By("Waiting until Trust-root sync job is created")
			trustRootSyncJob := &batchv1.Job{}
			Eventually(func(ctx context.Context) error {
				return suite.Client().Get(ctx, types.NamespacedName{Name: "trust-root-sync", Namespace: TufNamespace}, trustRootSyncJob)
			}).WithContext(ctx).Should(Succeed())

			By("Move to Trust-root sync job to completed")
			trustRootSyncJob.Status.Conditions = []batchv1.JobCondition{
				{Status: corev1.ConditionTrue, Type: batchv1.JobComplete, Reason: state.Ready.String()},
				{Status: corev1.ConditionTrue, Type: batchv1.JobSuccessCriteriaMet, Reason: state.Ready.String()},
			}
			syncNow := metav1.Now()
			trustRootSyncJob.Status.StartTime = &syncNow
			trustRootSyncJob.Status.CompletionTime = &syncNow
			Expect(suite.Client().Status().Update(ctx, trustRootSyncJob)).Should(Succeed())

			By("Creating succeeded sync job pod with targets version")
			syncPod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "trust-root-sync-pod",
					Namespace: TufNamespace,
					Labels: map[string]string{
						batchv1.ControllerUidLabel: string(trustRootSyncJob.UID),
					},
				},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  "trust-root-sync",
						Image: "test",
					}},
				},
			}
			Expect(suite.Client().Create(ctx, syncPod)).To(Succeed())
			syncPod.Status.Phase = corev1.PodSucceeded
			syncPod.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name: "trust-root-sync",
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Message: `{"targets":{"version":1}}`},
				},
			}}
			Expect(suite.Client().Status().Update(ctx, syncPod)).To(Succeed())

			By("Checking if Trust-root is published")
			Eventually(func(g Gomega, ctx context.Context) bool {
				g.Expect(suite.Client().Get(ctx, typeNamespaceName, found)).Should(Succeed())
				return meta.IsStatusConditionTrue(found.Status.Conditions, tufConstants.TrustRootSynced)
			}).WithContext(ctx).Should(BeTrue())
			Expect(found.Status.TrustRoot).ToNot(BeNil())
			Expect(found.Status.TrustRoot.Published).ToNot(BeNil())
			Expect(found.Status.TrustRoot.Published.Fulcio).To(HaveLen(1))
			Expect(found.Status.TrustRoot.Published.Fulcio[0].URL).To(Equal("https://fulcio.example.com"))
			Expect(found.Status.TrustRoot.Published.Rekor).To(HaveLen(1))
			Expect(found.Status.TrustRoot.Published.Rekor[0].URL).To(Equal("https://rekor.example.com"))
			Expect(found.Status.TrustRoot.Published.Ctlog).To(HaveLen(1))
			Expect(found.Status.TrustRoot.Published.Ctlog[0].URL).To(Equal("https://ctlog.example.com"))
			Expect(found.Status.TrustRoot.LastPublishTime).To(Not(BeNil()))
			Expect(found.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(1)))

			By("Checking if controller will return deployment to desired state")
			deployment = &appsv1.Deployment{}
			Eventually(func(ctx context.Context) error {
				return suite.Client().Get(ctx, types.NamespacedName{Name: tufConstants.DeploymentName, Namespace: TufNamespace}, deployment)
			}).WithContext(ctx).Should(Succeed())
			replicas := int32(99)
			deployment.Spec.Replicas = &replicas
			Expect(suite.Client().Status().Update(ctx, deployment)).Should(Succeed())
			Eventually(func(g Gomega, ctx context.Context) int32 {
				deployment = &appsv1.Deployment{}
				g.Expect(suite.Client().Get(ctx, types.NamespacedName{Name: tufConstants.DeploymentName, Namespace: TufNamespace}, deployment)).Should(Succeed())
				return *deployment.Spec.Replicas
			}).WithContext(ctx).Should(Equal(int32(1)))
		})
	})
})

func setStatusURL(obj apis.AddressableObject, url string) bool {
	v := reflect.ValueOf(obj)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return false
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		return false
	}
	status := v.FieldByName("Status")
	if !status.IsValid() || status.Kind() != reflect.Struct {
		return false
	}
	urlField := status.FieldByName("URL")
	if !urlField.IsValid() || urlField.Kind() != reflect.String || !urlField.CanSet() {
		return false
	}
	urlField.SetString(url)
	return true
}
