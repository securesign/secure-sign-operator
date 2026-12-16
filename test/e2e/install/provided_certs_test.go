//go:build integration

package install

import (
	"bytes"

	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"github.com/securesign/operator/test/e2e/support/postgresql"
	"github.com/securesign/operator/test/e2e/support/steps"
	"github.com/securesign/operator/test/e2e/support/tas/securesign"
	"github.com/securesign/operator/test/e2e/support/tas/tsa"
	"github.com/securesign/operator/test/e2e/support/tas/tuf"

	"github.com/securesign/operator/test/e2e/support/tas"
	"github.com/securesign/operator/test/e2e/support/tas/ctlog"
	"github.com/securesign/operator/test/e2e/support/tas/fulcio"
	"github.com/securesign/operator/test/e2e/support/tas/rekor"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/test/e2e/support"
	v1 "k8s.io/api/core/v1"
)

var _ = Describe("Securesign install with provided certs", Ordered, func() {
	cli, _ := support.CreateClient()

	var targetImageName string
	var namespace *v1.Namespace
	var s *rhtasv1.Securesign
	var fipsEnabled bool

	BeforeAll(steps.DetectAndConfigureFIPS(cli, func(enabled bool) {
		fipsEnabled = enabled
	}))

	BeforeAll(steps.CreateNamespace(cli, func(new *v1.Namespace) {
		namespace = new
	}))

	BeforeAll(func(ctx SpecContext) {
		if fipsEnabled {
			Expect(postgresql.CreateDB(ctx, cli, namespace.Name, postgresql.DefaultSecretName, "fips-password")).To(Succeed())
			postgresql.WaitAndLoadSchema(ctx, cli, namespace.Name)
		}
	})

	BeforeAll(func(ctx SpecContext) {
		s = securesign.Create(namespace.Name, "test",
			securesign.ChooseDefaults(fipsEnabled, namespace.Name),
			securesign.WithProvidedCerts(),
		)
	})

	BeforeAll(func(ctx SpecContext) {
		targetImageName = support.PrepareImage(ctx)
	})

	Describe("Install with provided certificates", func() {
		BeforeAll(func(ctx SpecContext) {
			Expect(cli.Create(ctx, ctlog.CreateSecret(namespace.Name, "my-ctlog-secret"))).To(Succeed())
			Expect(cli.Create(ctx, fulcio.CreateSecret(namespace.Name, "my-fulcio-secret"))).To(Succeed())
			Expect(cli.Create(ctx, rekor.CreateSecret(namespace.Name, "my-rekor-secret"))).To(Succeed())
			Expect(cli.Create(ctx, tsa.CreateSecrets(namespace.Name, "test-tsa-secret"))).To(Succeed())
			Expect(cli.Create(ctx, s)).To(Succeed())
		})

		It("Fulcio is running with mounted certs", func(ctx SpecContext) {
			fulcio.Verify(ctx, cli, namespace.Name, s.Name)
			server := fulcio.GetServerPod(ctx, cli, namespace.Name)()
			Expect(server).NotTo(BeNil())

			sp := []v1.SecretProjection{}
			for _, volume := range server.Spec.Volumes {
				if volume.Name == "fulcio-cert" {
					for _, source := range volume.Projected.Sources {
						sp = append(sp, *source.Secret)
					}
				}
			}

			Expect(sp).To(
				ContainElement(
					WithTransform(func(sp v1.SecretProjection) string {
						return sp.Name
					}, Equal("my-fulcio-secret")),
				))

		})

		It("Rekor is running with mounted certs", func(ctx SpecContext) {
			rekor.Verify(ctx, cli, namespace.Name, s.Name, true)
			server := rekor.GetServerPod(ctx, cli, namespace.Name)
			Expect(server).NotTo(BeNil())
			Expect(server.Spec.Volumes).To(
				ContainElement(
					WithTransform(func(volume v1.Volume) string {
						if volume.Secret != nil {
							return volume.Secret.SecretName
						}
						return ""
					}, Equal("my-rekor-secret")),
				))

		})

		It("tsa is running with mounted certs", func(ctx SpecContext) {
			tsa.Verify(ctx, cli, namespace.Name, s.Name)
			tsa := tsa.GetServerPod(ctx, cli, namespace.Name)()
			Expect(tsa).NotTo(BeNil())
			Expect(tsa.Spec.Volumes).To(
				ContainElement(
					WithTransform(func(volume v1.Volume) string {
						if volume.Secret != nil {
							return volume.Secret.SecretName
						}
						return ""
					}, Equal("test-tsa-secret")),
				))
		})

		It("All other components are running", func(ctx SpecContext) {
			tas.VerifyAllComponents(ctx, cli, s, !fipsEnabled, true)
		})

		It("Tuf is running with provided trustmaterial", func(ctx SpecContext) {
			s = securesign.Get(ctx, cli, namespace.Name, s.Name)
			t := tuf.Get(ctx, cli, namespace.Name, s.Name)
			Expect(t).NotTo(BeNil())

			for secret, published := range map[*rhtasv1.SecretKeySelector][]trustroot.TrustRootBinder{
				{
					LocalObjectReference: rhtasv1.LocalObjectReference{
						Name: "my-rekor-secret",
					},
					Key: "public",
				}: asTrustRootBinding(t.Status.TrustRoot.Published.Rekor),
				s.Spec.Fulcio.Signer.CertificateChain.CertificateChainRef: asTrustRootBinding(t.Status.TrustRoot.Published.Fulcio),
				{
					LocalObjectReference: rhtasv1.LocalObjectReference{
						Name: "my-ctlog-secret",
					},
					Key: "public",
				}: asTrustRootBinding(t.Status.TrustRoot.Published.Ctlog),
				s.Spec.TimestampAuthority.Signer.CertificateChain.CertificateChainRef: asTrustRootBinding(t.Status.TrustRoot.Published.Tsa),
			} {
				Expect(published).To(HaveLen(1))
				published, err := kubernetes.GetSecretData(ctx, cli, namespace.Name, published[0].GetSecretRef())
				Expect(err).NotTo(HaveOccurred())
				expected, err := kubernetes.GetSecretData(ctx, cli, namespace.Name, secret)
				Expect(err).NotTo(HaveOccurred())
				Expect(bytes.TrimSpace(published)).To(Equal(bytes.TrimSpace(expected)))
			}
		})

		It("Use cosign cli", func(ctx SpecContext) {
			s = securesign.Get(ctx, cli, namespace.Name, s.Name)
			tas.VerifyByCosign(ctx, targetImageName, s.Status.TufStatus.URL, s.Status.FulcioStatus.URL, s.Status.RekorStatus.URL, s.Status.TSAStatus.URL)
		})
	})
})

func asTrustRootBinding[T trustroot.TrustRootBinder](binder []T) []trustroot.TrustRootBinder {
	o := make([]trustroot.TrustRootBinder, len(binder))
	for i, b := range binder {
		o[i] = b
	}
	return o
}
