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

package v1alpha1

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Conversion webhook", func() {
	const testNs = "default"

	Context("CTlog", func() {
		It("should create v1 and read as v1alpha1", func() {
			v1obj := &rhtasv1.CTlog{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ctlog-v1-test",
					Namespace: testNs,
				},
				Spec: rhtasv1.CTlogSpec{
					PodRequirements: rhtasv1.PodRequirements{Replicas: ptr.To[int32](1)},
					Logs: []rhtasv1.CTLogConfig{
						{
							LogId:  ptr.To[int64](12345),
							Prefix: "trusted-artifact-signer",
							Active: ptr.To(true),
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &CTlog{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "ctlog-v1-test", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.TreeID).ToNot(BeNil())
			Expect(*v1alpha1obj.Spec.TreeID).To(Equal(int64(12345)))
		})

		It("should create v1alpha1 and read as v1", func() {
			v1alpha1obj := &CTlog{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "ctlog-v1alpha1-test",
					Namespace: testNs,
				},
				Spec: CTlogSpec{
					TreeID: ptr.To[int64](67890),
					PrivateKeyRef: &SecretKeySelector{
						Key: "key",
						LocalObjectReference: LocalObjectReference{
							Name: "private-key-secret",
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, v1alpha1obj)).To(Succeed())

			v1obj := &rhtasv1.CTlog{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "ctlog-v1alpha1-test", Namespace: testNs}, v1obj)).To(Succeed())
			Expect(v1obj.Spec.Logs).ToNot(BeEmpty())
			Expect(v1obj.Spec.Logs[0].LogId).ToNot(BeNil())
			Expect(*v1obj.Spec.Logs[0].LogId).To(Equal(int64(67890)))
		})
	})

	Context("Rekor", func() {
		It("should round-trip v1 -> v1alpha1 -> v1 through the API server", func() {
			v1obj := &rhtasv1.Rekor{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "rekor-roundtrip",
					Namespace: testNs,
				},
				Spec: rhtasv1.RekorSpec{
					TreeID: ptr.To[int64](11111),
					Signer: rhtasv1.RekorSigner{Type: rhtasv1.SignerTypeSecret},
					Attestations: rhtasv1.RekorAttestations{
						Enabled: ptr.To(true),
						URL:     "file:///var/run/attestations?no_tmp_dir=true",
					},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &Rekor{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "rekor-roundtrip", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Signer.KMS).To(Equal("secret"))
			Expect(v1alpha1obj.Spec.Attestations.Enabled).ToNot(BeNil())
			Expect(*v1alpha1obj.Spec.Attestations.Enabled).To(BeTrue())

			v1ReadBack := &rhtasv1.Rekor{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "rekor-roundtrip", Namespace: testNs}, v1ReadBack)).To(Succeed())
			Expect(equality.Semantic.DeepEqual(v1obj.Spec, v1ReadBack.Spec)).To(BeTrue(),
				"v1 -> API server -> v1 spec should be identical")
		})
	})

	Context("Fulcio", func() {
		It("should preserve OIDC config across versions", func() {
			v1obj := &rhtasv1.Fulcio{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fulcio-oidc-test",
					Namespace: testNs,
				},
				Spec: rhtasv1.FulcioSpec{
					Config: rhtasv1.FulcioConfig{
						OIDCIssuers: []rhtasv1.OIDCIssuer{
							{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
						},
					},
					Signer: rhtasv1.FulcioSigner{Type: "file", CertificateChain: rhtasv1.FulcioCertificateChain{OrganizationName: "Red Hat"}},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &Fulcio{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "fulcio-oidc-test", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Config.OIDCIssuers).To(HaveLen(1))
			Expect(v1alpha1obj.Spec.Config.OIDCIssuers[0].Issuer).To(Equal("https://accounts.google.com"))
			Expect(v1alpha1obj.Spec.Certificate.OrganizationName).To(Equal("Red Hat"))
		})
	})

	Context("Trillian", func() {
		It("should convert database config between versions", func() {
			v1obj := &rhtasv1.Trillian{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "trillian-convert-test",
					Namespace: testNs,
				},
				Spec: rhtasv1.TrillianSpec{
					Db: rhtasv1.TrillianDB{
						Create:   ptr.To(true),
						Provider: "mysql",
					},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &Trillian{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "trillian-convert-test", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Db.Create).ToNot(BeNil())
			Expect(*v1alpha1obj.Spec.Db.Create).To(BeTrue())
			Expect(v1alpha1obj.Spec.Db.Provider).To(Equal("mysql"))
		})
	})

	Context("Tuf", func() {
		It("should expose only configured trust root bindings in v1alpha1", func() {
			v1obj := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tuf-keys-test",
					Namespace: testNs,
				},
				Spec: rhtasv1.TufSpec{
					Port: 80,
					Rekor: []rhtasv1.TrustRootBinding{
						{
							TargetName: rhtasv1.TufKeyRekor,
							SecretRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "rekor-key"},
								Key:                  "public",
							},
						},
					},
					// Tsa left nil: excluded from the trust root.
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &Tuf{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "tuf-keys-test", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Port).To(Equal(int32(80)))

			Expect(v1alpha1obj.Spec.Keys).To(Equal([]TufKey{{
				Name: rhtasv1.TufKeyRekor,
				SecretRef: &SecretKeySelector{
					LocalObjectReference: LocalObjectReference{Name: "rekor-key"},
					Key:                  "public",
				},
			}}))
		})

		It("should preserve trust root bindings after a v1alpha1 update with no visible keys", func() {
			v1obj := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "tuf-defaulted-keys", Namespace: testNs},
				Spec: rhtasv1.TufSpec{
					Rekor: []rhtasv1.TrustRootBinding{{
						ServiceReference: rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "rekor", Namespace: testNs}},
					}},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())
			Expect(v1obj.Spec.Rekor[0].TargetName).To(Equal("rekor-rekor.pub"))

			key := getKey(v1obj)
			v1alpha1obj := &Tuf{}
			Expect(k8sClient.Get(ctx, key, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Keys).To(BeEmpty())
			v1alpha1obj.Spec.Port = 8080
			Expect(k8sClient.Update(ctx, v1alpha1obj)).To(Succeed())

			v1ReadBack := &rhtasv1.Tuf{}
			Expect(k8sClient.Get(ctx, key, v1ReadBack)).To(Succeed())
			Expect(v1ReadBack.Spec.Port).To(Equal(int32(8080)))
			Expect(v1ReadBack.Spec.Rekor).To(Equal(v1obj.Spec.Rekor))
			Expect(v1ReadBack.Spec.Ctlog).To(BeEmpty())
			Expect(v1ReadBack.Spec.Fulcio).To(BeEmpty())
			Expect(v1ReadBack.Spec.Tsa).To(BeEmpty())

			By("adding a TSA endpoint through v1alpha1")
			v1alpha1obj.Spec.Tsa.Address = "https://tsa.example.com"
			Expect(k8sClient.Update(ctx, v1alpha1obj)).To(Succeed())
			Expect(k8sClient.Get(ctx, key, v1ReadBack)).To(Succeed())
			Expect(v1ReadBack.Spec.Tsa).To(Equal([]rhtasv1.TrustRootBinding{{
				TargetName:       rhtasv1.TufKeyTSA,
				ServiceReference: rhtasv1.ServiceReference{URL: "https://tsa.example.com"},
			}}))
		})

		It("should merge added and edited legacy bindings from a v1alpha1 update", func() {
			v1obj := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Name: "tuf-legacy-binding-edits", Namespace: testNs},
				Spec: rhtasv1.TufSpec{
					Rekor: []rhtasv1.TrustRootBinding{{
						TargetName:       "rekor-prod.pub",
						ServiceReference: rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "rekor-prod", Namespace: testNs}},
					}},
					Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{
						TrustRootBinding: rhtasv1.TrustRootBinding{
							TargetName:       rhtasv1.TufKeyFulcio,
							ServiceReference: rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "fulcio", Namespace: testNs}},
						},
						OIDCIssuers: []string{"https://issuer.example.com"},
					}},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			key := getKey(v1obj)
			v1alpha1obj := &Tuf{}
			Expect(k8sClient.Get(ctx, key, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Keys).To(HaveExactElements(TufKey{Name: rhtasv1.TufKeyFulcio}))
			v1alpha1obj.Spec.Keys = append(v1alpha1obj.Spec.Keys, TufKey{
				Name:      rhtasv1.TufKeyRekor,
				SecretRef: &SecretKeySelector{LocalObjectReference: LocalObjectReference{Name: "rekor-key"}, Key: "public"},
			})
			v1alpha1obj.Spec.Fulcio.Address = "https://fulcio.example.com"
			Expect(k8sClient.Update(ctx, v1alpha1obj)).To(Succeed())

			v1ReadBack := &rhtasv1.Tuf{}
			Expect(k8sClient.Get(ctx, key, v1ReadBack)).To(Succeed())
			Expect(v1ReadBack.Spec.Rekor).To(HaveExactElements(v1obj.Spec.Rekor[0], rhtasv1.TrustRootBinding{
				TargetName: rhtasv1.TufKeyRekor,
				SecretRef:  &rhtasv1.SecretKeySelector{LocalObjectReference: rhtasv1.LocalObjectReference{Name: "rekor-key"}, Key: "public"},
			}))
			wantFulcio := v1obj.Spec.Fulcio[0]
			wantFulcio.ServiceReference = rhtasv1.ServiceReference{URL: "https://fulcio.example.com"}
			Expect(v1ReadBack.Spec.Fulcio).To(HaveExactElements(wantFulcio))
		})
	})

	Context("TimestampAuthority", func() {
		It("should preserve signer config across versions", func() {
			v1alpha1obj := &TimestampAuthority{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tsa-signer-test",
					Namespace: testNs,
				},
				Spec: TimestampAuthoritySpec{
					Signer: TimestampAuthoritySigner{
						CertificateChain: CertificateChain{
							RootCA: &TsaCertificateAuthority{
								OrganizationName: "Test Org",
							},
							LeafCA: &TsaCertificateAuthority{
								OrganizationName: "Test Org",
							},
							IntermediateCA: []*TsaCertificateAuthority{
								{OrganizationName: "Test Org"},
							},
						},
					},
					NTPMonitoring: NTPMonitoring{Enabled: true},
				},
			}
			Expect(k8sClient.Create(ctx, v1alpha1obj)).To(Succeed())

			v1obj := &rhtasv1.TimestampAuthority{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "tsa-signer-test", Namespace: testNs}, v1obj)).To(Succeed())
			Expect(v1obj.Spec.Signer.CertificateChain.RootCA).ToNot(BeNil())
			Expect(v1obj.Spec.Signer.CertificateChain.RootCA.OrganizationName).To(Equal("Test Org"))
			Expect(v1obj.Spec.NTPMonitoring.Enabled).To(HaveValue(BeTrue()))
		})
	})

	Context("Securesign", func() {
		It("should convert umbrella CR between versions", func() {
			v1obj := &rhtasv1.Securesign{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "securesign-test",
					Namespace: testNs,
				},
				Spec: rhtasv1.SecuresignSpec{
					Rekor: rhtasv1.RekorSpec{
						Signer: rhtasv1.RekorSigner{Type: rhtasv1.SignerTypeSecret},
					},
					Fulcio: rhtasv1.FulcioSpec{
						Config: rhtasv1.FulcioConfig{
							OIDCIssuers: []rhtasv1.OIDCIssuer{
								{Issuer: "https://accounts.google.com", ClientID: "sigstore", Type: "email"},
							},
						},
						Signer: rhtasv1.FulcioSigner{Type: "file", CertificateChain: rhtasv1.FulcioCertificateChain{OrganizationName: "Red Hat"}},
					},
					Ctlog: rhtasv1.CTlogSpec{
						Logs: []rhtasv1.CTLogConfig{
							{
								Prefix: "trusted-artifact-signer",
								Active: ptr.To(true),
								Signer: &rhtasv1.CTlogSigner{Type: "file"},
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, v1obj)).To(Succeed())

			v1alpha1obj := &Securesign{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "securesign-test", Namespace: testNs}, v1alpha1obj)).To(Succeed())
			Expect(v1alpha1obj.Spec.Rekor.Signer.KMS).To(Equal("secret"))
			Expect(v1alpha1obj.Spec.Fulcio.Certificate.OrganizationName).To(Equal("Red Hat"))
		})
	})
})
