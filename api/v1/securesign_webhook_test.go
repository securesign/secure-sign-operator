package v1

import (
	"testing"

	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSecuresignDefaulterLegacyTufTargetNames(t *testing.T) {
	g := NewWithT(t)
	legacy := &Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "prod", Namespace: "tas"},
		Spec: SecuresignSpec{Tuf: TufSpec{
			Rekor: []TrustRootBinding{{ServiceReference: ServiceReference{
				Ref: &ServiceReferenceRef{Name: "prod", Namespace: "tas"},
			}}},
		}},
	}
	defaulter := &SecuresignDefaulter{}

	updated := legacy.DeepCopy()
	added := TrustRootBinding{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "staging", Namespace: "tas"}}}
	updated.Spec.Tuf.Rekor = append([]TrustRootBinding{added}, updated.Spec.Tuf.Rekor...)
	g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Update, legacy), updated)).To(Succeed())
	g.Expect(updated.Spec.Tuf.Rekor[0].TargetName).To(Equal("rekor-staging.pub"))
	g.Expect(updated.Spec.Tuf.Rekor[1].TargetName).To(Equal(TufKeyRekor))

	created := legacy.DeepCopy()
	g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Create, nil), created)).To(Succeed())
	g.Expect(created.Spec.Tuf.Rekor[0].TargetName).To(Equal("rekor-prod.pub"))
}

func TestSecuresignSparseTufBindings(t *testing.T) {
	meta := metav1.ObjectMeta{Name: "prod", Namespace: "tas"}
	sibling := &ServiceReferenceRef{Name: meta.Name, Namespace: meta.Namespace}
	// A 1.5.x object could contain both defaulted refs and unresolved placeholders.
	stored := &Securesign{ObjectMeta: meta, Spec: SecuresignSpec{Tuf: TufSpec{
		Rekor: []TrustRootBinding{{ServiceReference: ServiceReference{Ref: sibling}}},
		Ctlog: []TrustRootBinding{{ServiceReference: ServiceReference{URL: "///trusted-artifact-signer"}}},
	}, TimestampAuthority: &TimestampAuthoritySpec{}}}
	manifest := &Securesign{ObjectMeta: meta, Spec: SecuresignSpec{TimestampAuthority: &TimestampAuthoritySpec{}}}
	manifest.Spec.Tuf.Fulcio = []TrustRootBindingWithOIDC{{}}
	defaulter := &SecuresignDefaulter{}
	t.Run("upgrading an unnamed binding assigns its legacy name once", func(t *testing.T) {
		g := NewWithT(t)
		upgraded := manifest.DeepCopy()
		g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Update, stored), upgraded)).To(Succeed())
		g.Expect(upgraded.Spec.Tuf.Rekor[0].TargetName).To(Equal(TufKeyRekor))
		g.Expect(upgraded.Spec.Tuf.Ctlog[0].TargetName).To(Equal(TufKeyCTFE))
		g.Expect(upgraded.Spec.Tuf.Fulcio[0].TargetName).To(Equal(TufKeyFulcio))
		g.Expect(upgraded.Spec.Tuf.Tsa[0].TargetName).To(Equal(TufKeyTSA))

		update := upgraded.DeepCopy()
		update.Spec.Tuf.Rekor[0].TargetName = ""
		g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Update, upgraded), update)).To(Succeed())
		g.Expect(update.Spec.Tuf.Rekor[0].TargetName).To(Equal("rekor-prod.pub"))
		g.Expect(update.Spec.Tuf.Ctlog[0].TargetName).To(Equal(TufKeyCTFE))
	})
	t.Run("new placeholders use the sibling name", func(t *testing.T) {
		g := NewWithT(t)
		created := manifest.DeepCopy()
		created.Spec.Tuf.Rekor = []TrustRootBinding{{}}
		created.Spec.Tuf.Fulcio[0].OIDCIssuers = []string{"https://issuer.example.com"}
		g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Create, nil), created)).To(Succeed())
		g.Expect(created.Spec.Tuf.Rekor[0].TargetName).To(Equal("rekor-prod.pub"))
		g.Expect(created.Spec.Tuf.Fulcio[0].Ref).To(Equal(sibling))
		g.Expect(created.Spec.Tuf.Fulcio[0].TargetName).To(Equal("fulcio_v1.crt-prod.pem"))
		g.Expect(created.Spec.Tuf.Fulcio[0].OIDCIssuers).To(Equal([]string{"https://issuer.example.com"}))
	})
	t.Run("omitted and empty lists point directly at their siblings", func(t *testing.T) {
		g := NewWithT(t)
		created := &Securesign{ObjectMeta: meta}
		created.Spec.Tuf.Ctlog = []TrustRootBinding{}
		g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Create, nil), created)).To(Succeed())
		g.Expect(created.Spec.Tuf.Rekor).To(Equal([]TrustRootBinding{{
			ServiceReference: ServiceReference{Ref: sibling}, TargetName: "rekor-prod.pub",
		}}))
		g.Expect(created.Spec.Tuf.Ctlog[0].Ref).To(Equal(sibling))
		g.Expect(created.Spec.Tuf.Fulcio[0].Ref).To(Equal(sibling))
		g.Expect(created.Spec.Tuf.Tsa).To(BeNil())
	})
	t.Run("enabling TSA after upgrade generates a new name", func(t *testing.T) {
		g := NewWithT(t)
		old := stored.DeepCopy()
		old.Spec.TimestampAuthority = nil
		update := manifest.DeepCopy()
		g.Expect(defaulter.Default(defaultingContext(t, admissionv1.Update, old), update)).To(Succeed())
		g.Expect(update.Spec.Tuf.Tsa[0].Ref).To(Equal(sibling))
		g.Expect(update.Spec.Tuf.Tsa[0].TargetName).To(Equal("tsa.certchain-prod.pem"))
	})
}
