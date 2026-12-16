package v1

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	_ "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

var _ = Describe("TUF", func() {

	Context("TufSpec", func() {
		It("defaults refresh timing and rejects a timestamp policy that leaves too little time to refresh", func() {
			created := generateMinimalTuf("tuf-refresh-policy")
			created.Spec.Metadata = &TufMetadataConfig{RoleAutoRefresh: true, Timestamp: &TufRoleConfig{
				ExpirationPolicy: &metav1.Duration{Duration: 24 * time.Hour},
			}}
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())
			Expect(created.Spec.Metadata.Timestamp.RefreshInterval.Duration).To(Equal(12 * time.Hour))
			created.Spec.Metadata.Timestamp.RefreshInterval.Duration = 23 * time.Hour
			Expect(k8sClient.Update(context.Background(), created)).
				To(MatchError(ContainSubstring("set refreshInterval to a positive duration no greater than expirationPolicy minus 3h")))
		})

		It("explains how to correct a defaulted refresh interval that leaves too little time", func() {
			created := generateMinimalTuf("tuf-short-root-policy")
			created.Spec.Metadata = &TufMetadataConfig{RoleAutoRefresh: true, Root: &TufRoleConfig{
				ExpirationPolicy: &metav1.Duration{Duration: 100 * time.Hour},
			}}
			Expect(k8sClient.Create(context.Background(), created)).
				To(MatchError(ContainSubstring("set refreshInterval to a positive duration no greater than expirationPolicy minus 72h")))

			created.Spec.Metadata.Root.RefreshInterval = &metav1.Duration{Duration: 28 * time.Hour}
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())
		})

		It("can be created", func() {
			created := generateMinimalTuf("tuf-create")
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

			fetched := &Tuf{}
			Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), fetched)).To(Succeed())
			Expect(fetched).To(Equal(created))
		})

		It("can be updated", func() {
			created := generateMinimalTuf("tuf-update")
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

			fetched := &Tuf{}
			Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), fetched)).To(Succeed())
			Expect(fetched).To(Equal(created))

			fetched.Spec.Port = 8080
			Expect(k8sClient.Update(context.Background(), fetched)).To(Succeed())
		})

		It("can be deleted", func() {
			created := generateMinimalTuf("tuf-delete")
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

			Expect(k8sClient.Delete(context.Background(), created)).To(Succeed())
			Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), created)).ToNot(Succeed())
		})

		When("changing external access setting", func() {
			It("enabled false->true", func() {
				created := generateMinimalTuf("tuf-access-1")
				created.Spec.Ingress.Enabled = ptr.To(false)
				Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

				fetched := &Tuf{}
				Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), fetched)).To(Succeed())
				Expect(fetched).To(Equal(created))

				fetched.Spec.Ingress.Enabled = ptr.To(true)
				Expect(k8sClient.Update(context.Background(), fetched)).To(Succeed())
			})

			It("enabled true->false", func() {
				created := generateMinimalTuf("tuf-access-2")
				created.Spec.Ingress.Enabled = ptr.To(true)
				Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

				fetched := &Tuf{}
				Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), fetched)).To(Succeed())
				Expect(fetched).To(Equal(created))

				fetched.Spec.Ingress.Enabled = ptr.To(false)
				Expect(apierrors.IsInvalid(k8sClient.Update(context.Background(), fetched))).To(BeTrue())
				Expect(k8sClient.Update(context.Background(), fetched)).
					To(MatchError(ContainSubstring("Feature cannot be disabled")))
			})
		})

		It("default constants are correct", func() {
			created := generateMinimalTuf("tuf-literals")
			Expect(k8sClient.Create(context.Background(), created)).To(Succeed())

			fetched := &Tuf{}
			Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(created), fetched)).To(Succeed())
			Expect(fetched.Spec.Port).To(Equal(int32(80)))
			Expect(fetched.Spec.Replicas).To(Equal(ptr.To(int32(1))))
			Expect(fetched.Spec.RootKeySecretRef).To(Equal(&LocalObjectReference{Name: "tuf-root-keys"}))
			Expect(fetched.Spec.Ctlog).To(BeEmpty())
			Expect(fetched.Spec.Rekor).To(BeEmpty())
			Expect(fetched.Spec.Fulcio).To(BeEmpty())
			Expect(fetched.Spec.Tsa).To(BeNil())
			Expect(fetched.Spec.Ingress.Enabled).To(Equal(ptr.To(false)))
		})

		Context("is validated", func() {
			It("port is negative", func() {
				invalidObject := generateMinimalTuf("port-negative")
				invalidObject.Spec.Port = -20
				Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), invalidObject))).To(BeTrue())
				Expect(k8sClient.Create(context.Background(), invalidObject)).
					To(MatchError(ContainSubstring("should be greater than or equal to 1")))
			})

			It("port is bigger than 65535", func() {
				invalidObject := generateMinimalTuf("port-large")
				invalidObject.Spec.Port = 65536
				Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), invalidObject))).To(BeTrue())
				Expect(k8sClient.Create(context.Background(), invalidObject)).
					To(MatchError(ContainSubstring("should be less than or equal to 65535")))
			})

			It("more than one ctlog binding is rejected", func() {
				invalidObject := generateMinimalTuf("too-many-ctlog")
				invalidObject.Spec.Ctlog = []TrustRootBinding{{}, {}}
				Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), invalidObject))).To(BeTrue())
				Expect(k8sClient.Create(context.Background(), invalidObject)).
					To(MatchError(ContainSubstring("Too many")))
			})

			When("service URL validation", func() {
				It("rejects ctlog without scheme", func() {
					obj := generateMinimalTuf("ctlog-no-scheme")
					obj.Spec.Ctlog = []TrustRootBinding{{ServiceReference: ServiceReference{URL: "ctlog:6963/path"}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), obj)).
						To(MatchError(ContainSubstring("url must follow the pattern scheme://host[:port]/path")))
				})

				It("rejects ctlog without path", func() {
					obj := generateMinimalTuf("ctlog-no-path")
					obj.Spec.Ctlog = []TrustRootBinding{{ServiceReference: ServiceReference{URL: "http://ctlog:6963"}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), obj)).
						To(MatchError(ContainSubstring("url must follow the pattern scheme://host[:port]/path")))
				})

				It("accepts ctlog with scheme and path", func() {
					obj := generateMinimalTuf("ctlog-valid")
					obj.Spec.Ctlog = []TrustRootBinding{{ServiceReference: ServiceReference{URL: "http://ctlog:6963/trusted-artifact-signer"}}}
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())
				})

				It("rejects fulcio without scheme", func() {
					obj := generateMinimalTuf("fulcio-no-scheme")
					obj.Spec.Fulcio = []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{ServiceReference: ServiceReference{URL: "fulcio:5554"}}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), obj)).
						To(MatchError(ContainSubstring("url must follow the pattern scheme://host[:port]")))
				})

				It("accepts fulcio with scheme", func() {
					obj := generateMinimalTuf("fulcio-valid")
					obj.Spec.Fulcio = []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{ServiceReference: ServiceReference{URL: "http://fulcio:5554"}}}}
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())
				})

				It("rejects rekor without scheme", func() {
					obj := generateMinimalTuf("rekor-no-scheme")
					obj.Spec.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{URL: "rekor:3000"}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), obj)).
						To(MatchError(ContainSubstring("url must follow the pattern scheme://host[:port]")))
				})

				It("accepts rekor with scheme", func() {
					obj := generateMinimalTuf("rekor-valid")
					obj.Spec.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{URL: "http://rekor:3000"}}}
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())
				})

				It("rejects tsa without scheme", func() {
					obj := generateMinimalTuf("tsa-no-scheme")
					obj.Spec.Tsa = &[]TrustRootBinding{{ServiceReference: ServiceReference{URL: "tsa:3000"}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), obj)).
						To(MatchError(ContainSubstring("url must follow the pattern scheme://host[:port]")))
				})

				It("accepts tsa with scheme", func() {
					obj := generateMinimalTuf("tsa-valid")
					obj.Spec.Tsa = &[]TrustRootBinding{{ServiceReference: ServiceReference{URL: "http://tsa:3000"}}}
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())
				})

				It("accepts a nil tsa (excluded from the trust root)", func() {
					obj := generateMinimalTuf("tsa-excluded")
					obj.Spec.Tsa = nil
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())

					fetched := &Tuf{}
					Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(obj), fetched)).To(Succeed())
					Expect(fetched.Spec.Tsa).To(BeNil())
				})

				It("rejects fulcio oidc issuer without scheme", func() {
					obj := generateMinimalTuf("oidc-no-scheme")
					obj.Spec.Fulcio = []TrustRootBindingWithOIDC{{OIDCIssuers: []string{"accounts.google.com"}}}
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), obj))).To(BeTrue())
				})

				It("accepts fulcio oidc issuer with scheme", func() {
					obj := generateMinimalTuf("oidc-valid")
					obj.Spec.Fulcio = []TrustRootBindingWithOIDC{{OIDCIssuers: []string{"https://accounts.google.com"}}}
					Expect(k8sClient.Create(context.Background(), obj)).To(Succeed())
				})
			})

			When("replicas", func() {
				It("nil", func() {
					validObject := generateMinimalTuf("replicas-nil")
					validObject.Spec.Replicas = nil
					Expect(k8sClient.Create(context.Background(), validObject)).To(Succeed())
				})

				It("positive with ReadWriteOnce", func() {
					invalidObject := generateMinimalTuf("replicas-positive")
					invalidObject.Spec.Replicas = ptr.To(int32(math.MaxInt32))
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), invalidObject))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), invalidObject)).
						To(MatchError(ContainSubstring("more than 1 replica, pvc.accessModes must include 'ReadWriteMany'")))
				})

				It("one with ReadWriteOnce", func() {
					validObject := generateMinimalTuf("replicas-single")
					validObject.Spec.Replicas = ptr.To(int32(1))
					Expect(k8sClient.Create(context.Background(), validObject)).To(Succeed())
				})

				It("positive with ReadWriteMany", func() {
					validObject := generateMinimalTuf("replicas-positive-rwm")
					validObject.Spec.Replicas = ptr.To(int32(235469))
					validObject.Spec.Pvc.AccessModes = []PersistentVolumeAccessMode{
						PersistentVolumeAccessMode(v1.ReadWriteMany),
					}
					Expect(k8sClient.Create(context.Background(), validObject)).To(Succeed())
				})

				It("negative", func() {
					invalidObject := generateMinimalTuf("replicas-negative")
					invalidObject.Spec.Replicas = ptr.To(int32(-1))
					Expect(apierrors.IsInvalid(k8sClient.Create(context.Background(), invalidObject))).To(BeTrue())
					Expect(k8sClient.Create(context.Background(), invalidObject)).
						To(MatchError(ContainSubstring("spec.replicas in body should be greater than or equal to 0")))
				})

				It("zero", func() {
					validObject := generateMinimalTuf("replicas-zero")
					validObject.Spec.Replicas = ptr.To(int32(0))
					Expect(k8sClient.Create(context.Background(), validObject)).To(Succeed())
				})
			})
		})

		Context("CR is fully populated", func() {
			It("outputs the CR", func() {
				tufInstance := Tuf{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tuf-full-manifest",
						Namespace: "default",
					},
					Spec: TufSpec{
						Port: 8181,
						Ingress: Ingress{
							Enabled: ptr.To(true),
							Host:    "hostname",
						},
						Rekor: []TrustRootBinding{
							{
								SecretRef: &SecretKeySelector{
									LocalObjectReference: LocalObjectReference{
										Name: "object",
									},
									Key: "key",
								},
							},
						},
					},
				}

				Expect(k8sClient.Create(context.Background(), &tufInstance)).To(Succeed())
				fetchedtuf := &Tuf{}
				Expect(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(&tufInstance), fetchedtuf)).To(Succeed())
				Expect(fetchedtuf.Spec).To(Equal(tufInstance.Spec))
			})
		})
	})
})

func TestTufMetadataDefaultsOnCreate(t *testing.T) {
	ctx := admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{Operation: admissionv1.Create},
	})
	spec := TufSpec{
		RootKeySecretRef: &LocalObjectReference{Name: "custom-tuf-keys"},
		Metadata: &TufMetadataConfig{
			RoleAutoRefresh: true,
			Timestamp:       &TufRoleConfig{ExpirationPolicy: &metav1.Duration{Duration: 24 * time.Hour}},
		},
	}
	tuf := &Tuf{Spec: *spec.DeepCopy()}
	if err := (&TufDefaulter{}).Default(ctx, tuf); err != nil {
		t.Fatal(err)
	}
	securesign := &Securesign{}
	securesign.Spec.Tuf = spec
	if err := (&SecuresignDefaulter{}).Default(ctx, securesign); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tuf.Spec.Metadata, securesign.Spec.Tuf.Metadata) {
		t.Fatal("Tuf and Securesign admission must default metadata equally")
	}
	metadata := tuf.Spec.Metadata
	const week = 7 * 24 * time.Hour
	for _, entry := range []struct {
		role     *TufRoleConfig
		key      string
		policy   time.Duration
		interval time.Duration
	}{
		{metadata.Root, "root.pem", 52 * week, 39 * week},
		{metadata.Targets, "targets.pem", 52 * week, 48 * week},
		{metadata.Snapshot, "snapshot.pem", 52 * week, 48 * week},
		{metadata.Timestamp, "timestamp.pem", 24 * time.Hour, 12 * time.Hour},
	} {
		if got := entry.role.Signer.KeyRef; got.Name != "custom-tuf-keys" || got.Key != entry.key {
			t.Errorf("%s signer = %+v", entry.key, got)
		}
		if entry.role.ExpirationPolicy.Duration != entry.policy || entry.role.RefreshInterval.Duration != entry.interval {
			t.Errorf("%s defaults = %v / %v", entry.key, entry.role.ExpirationPolicy, entry.role.RefreshInterval)
		}
	}
	tuf.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: GroupVersion.String(),
		Kind:       "Securesign",
		Name:       "owner",
		Controller: ptr.To(true),
	}}
	tuf.Spec.Metadata = &TufMetadataConfig{RoleAutoRefresh: true}
	if err := (&TufDefaulter{}).Default(ctx, tuf); err != nil {
		t.Fatal(err)
	}
	if tuf.Spec.Metadata.Timestamp != nil {
		t.Fatal("the child webhook must leave metadata defaulting to its Securesign owner")
	}
}

func TestTufMetadataDefaultsOnUpdate(t *testing.T) {
	ctx := admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{Operation: admissionv1.Update},
	})
	tuf := &Tuf{}
	if err := (&TufDefaulter{}).Default(ctx, tuf); err != nil {
		t.Fatal(err)
	}
	if tuf.Spec.Metadata != nil {
		t.Fatal("an existing resource without refresh configuration must retain an empty metadata spec")
	}
	tuf.Spec.Metadata = &TufMetadataConfig{RoleAutoRefresh: true}
	if err := (&TufDefaulter{}).Default(ctx, tuf); err != nil {
		t.Fatal(err)
	}
	if tuf.Spec.Metadata.Root.Signer != nil || tuf.Spec.Metadata.Timestamp.Signer != nil {
		t.Fatal("enabling refresh on an existing resource must not add signers")
	}
	if tuf.Spec.Metadata.Timestamp.ExpirationPolicy == nil || tuf.Spec.Metadata.Timestamp.RefreshInterval == nil {
		t.Fatal("enabling refresh must persist the timing defaults")
	}
}

func TestLegacyCreateSkipsTufMetadataDefaults(t *testing.T) {
	req := admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Operation:   admissionv1.Create,
			RequestKind: &metav1.GroupVersionKind{Group: GroupVersion.Group, Version: "v1alpha1", Kind: "Tuf"},
		},
	}
	tuf := &Tuf{}
	if err := (&TufDefaulter{}).Default(admission.NewContextWithRequest(context.Background(), req), tuf); err != nil {
		t.Fatal(err)
	}
	if tuf.Spec.Metadata != nil || tuf.Spec.RootKeySecretRef == nil {
		t.Fatalf("expected legacy Tuf defaults, got metadata %+v, root key Secret %+v", tuf.Spec.Metadata, tuf.Spec.RootKeySecretRef)
	}

	req.RequestKind = &metav1.GroupVersionKind{Group: GroupVersion.Group, Version: "v1alpha1", Kind: "Securesign"}
	securesign := &Securesign{}
	if err := (&SecuresignDefaulter{}).Default(admission.NewContextWithRequest(context.Background(), req), securesign); err != nil {
		t.Fatal(err)
	}
	if securesign.Spec.Tuf.Metadata != nil {
		t.Fatalf("expected no metadata defaults on legacy Securesign, got %+v", securesign.Spec.Tuf.Metadata)
	}
	if len(securesign.Spec.Tuf.Rekor) != 1 || securesign.Spec.Tuf.Rekor[0].Ref == nil {
		t.Fatal("expected the default Rekor binding on legacy Securesign")
	}
}

func generateMinimalTuf(name string) *Tuf {
	return &Tuf{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
		},
	}
}
