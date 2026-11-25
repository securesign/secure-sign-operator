//go:build integration

package install

import (
	"bytes"

	"github.com/securesign/operator/internal/utils/kubernetes"
	"github.com/securesign/operator/test/e2e/support/postgresql"
	"github.com/securesign/operator/test/e2e/support/steps"
	"github.com/securesign/operator/test/e2e/support/tas/securesign"
	"github.com/securesign/operator/test/e2e/support/tas/tsa"

	"github.com/securesign/operator/test/e2e/support/tas"
	"github.com/securesign/operator/test/e2e/support/tas/ctlog"
	"github.com/securesign/operator/test/e2e/support/tas/fulcio"
	"github.com/securesign/operator/test/e2e/support/tas/rekor"
	"github.com/securesign/operator/test/e2e/support/tas/tuf"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/test/e2e/support"
	v1 "k8s.io/api/core/v1"
)

var _ = Describe("Securesign key autodiscovery test", Ordered, func() {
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

		It("All components are running", func(ctx SpecContext) {
			tas.VerifyAllComponents(ctx, cli, s, !fipsEnabled, true)
		})

		It("Verify TUF keys", func(ctx SpecContext) {
			t := tuf.Get(ctx, cli, namespace.Name, s.Name)
			Expect(t).ToNot(BeNil())
			Expect(t.Status.TrustRoot).ToNot(BeNil())
			published := t.Status.TrustRoot.Published
			Expect(published).ToNot(BeNil())
			Expect(published.Fulcio).To(HaveLen(1))
			Expect(published.Rekor).To(HaveLen(1))
			Expect(published.Ctlog).To(HaveLen(1))
			Expect(published.Tsa).To(HaveLen(1))

			verify := func(binding rhtasv1.TrustRootBinding, targetName string, expectedRef *rhtasv1.SecretKeySelector) {
				Expect(binding.TargetName).To(Equal(targetName))
				Expect(binding.SecretRef).ToNot(BeNil(), "published target %s", targetName)
				actual, err := kubernetes.GetSecretData(ctx, cli, namespace.Name, binding.SecretRef)
				Expect(err).ToNot(HaveOccurred())
				expected, err := kubernetes.GetSecretData(ctx, cli, namespace.Name, expectedRef)
				Expect(err).ToNot(HaveOccurred())
				Expect(bytes.TrimSpace(actual)).To(Equal(bytes.TrimSpace(expected)), "published target %s", targetName)
			}

			verify(published.Fulcio[0].TrustRootBinding, rhtasv1.TufKeyFulcio, s.Spec.Fulcio.Signer.CertificateChain.CertificateChainRef)
			rekorRef := s.Spec.Rekor.Signer.KeyRef.DeepCopy()
			rekorRef.Key = "public"
			verify(published.Rekor[0], rhtasv1.TufKeyRekor, rekorRef)
			ctlogRef := s.Spec.Ctlog.Logs[0].Signer.File.PrivateKeyRef.DeepCopy()
			ctlogRef.Key = "public"
			verify(published.Ctlog[0], rhtasv1.TufKeyCTFE, ctlogRef)
			tsaRef := s.Spec.TimestampAuthority.Signer.CertificateChain.CertificateChainRef.DeepCopy()
			tsaRef.Key = "certificateChain"
			verify(published.Tsa[0], rhtasv1.TufKeyTSA, tsaRef)
		})

		It("Use cosign cli", func(ctx SpecContext) {
			s = securesign.Get(ctx, cli, namespace.Name, s.Name)
			tas.VerifyByCosign(ctx, targetImageName, s.Status.TufStatus.URL, s.Status.FulcioStatus.URL, s.Status.RekorStatus.URL, s.Status.TSAStatus.URL)
		})
	})
})
