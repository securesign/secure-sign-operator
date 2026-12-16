//go:build integration

package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action/trustmaterial"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/test/e2e/support"
	"github.com/securesign/operator/test/e2e/support/steps"
	"github.com/securesign/operator/test/e2e/support/tas/tsa"
	"github.com/securesign/operator/test/e2e/support/tas/tuf"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/cert"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("Standalone TUF", func() {
	cli, configErr := support.CreateClient()
	var namespace *v1.Namespace

	BeforeEach(func() {
		Expect(configErr).NotTo(HaveOccurred())
	})
	BeforeEach(steps.CreateNamespace(cli, func(ns *v1.Namespace) {
		namespace = ns
	}))

	It("publishes, rotates, and removes TSA trust through the TUF spec", func(ctx SpecContext) {
		By("Installing TUF with an empty repository")
		instance := &rhtasv1.Tuf{
			ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: namespace.Name},
			Spec:       rhtasv1.TufSpec{Ingress: rhtasv1.Ingress{Enabled: ptr.To(true)}},
		}
		Expect(cli.Create(ctx, instance)).To(Succeed())
		tuf.Verify(ctx, cli, instance.Namespace, instance.Name)
		tufKey := client.ObjectKeyFromObject(instance)

		By("Installing a standalone TimestampAuthority")
		certificateAuthority := func(commonName string) *rhtasv1.TsaCertificateAuthority {
			return &rhtasv1.TsaCertificateAuthority{
				CommonName:        commonName,
				OrganizationName:  "TUF e2e",
				OrganizationEmail: "tsa@example.com",
			}
		}
		authority := &rhtasv1.TimestampAuthority{
			ObjectMeta: metav1.ObjectMeta{Name: "test-tsa", Namespace: namespace.Name},
			Spec: rhtasv1.TimestampAuthoritySpec{
				NTPMonitoring: rhtasv1.NTPMonitoring{Enabled: ptr.To(false)},
				Signer: rhtasv1.TimestampAuthoritySigner{
					CertificateChain: rhtasv1.CertificateChain{
						RootCA:         certificateAuthority("TUF e2e root"),
						IntermediateCA: []*rhtasv1.TsaCertificateAuthority{certificateAuthority("TUF e2e intermediate")},
						LeafCA:         certificateAuthority("TUF e2e leaf"),
					},
				},
			},
		}
		Expect(cli.Create(ctx, authority)).To(Succeed())
		tsa.Verify(ctx, cli, authority.Namespace, authority.Name)
		Expect(cli.Get(ctx, client.ObjectKeyFromObject(authority), authority)).To(Succeed())
		Expect(authority.Status.URL).NotTo(BeEmpty())
		Expect(authority.Status.CertificateChain).NotTo(BeEmpty())

		setTSABindings := func(bindings ...rhtasv1.TrustRootBinding) []rhtasv1.TrustRootBinding {
			GinkgoHelper()
			var applied []rhtasv1.TrustRootBinding
			Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
				current := &rhtasv1.Tuf{}
				if err := cli.Get(ctx, tufKey, current); err != nil {
					return err
				}
				current.Spec.Tsa = bindings
				if err := cli.Update(ctx, current); err != nil {
					return err
				}
				applied = current.Spec.Tsa
				return nil
			})).To(Succeed())
			return applied
		}

		start := metav1.NewTime(time.Now().UTC().Truncate(time.Second).Add(-time.Minute))
		binding := rhtasv1.TrustRootBinding{
			TargetName: rhtasv1.TufKeyTSA,
			ServiceReference: rhtasv1.ServiceReference{
				Ref: &rhtasv1.ServiceReferenceRef{Name: authority.Name, Namespace: authority.Namespace},
			},
			ValidFor: &rhtasv1.ValidFor{Start: &start},
		}

		By("Adding a TSA binding with an open-ended validity window")
		setTSABindings(binding)
		published := waitForTUFPublication(ctx, cli, tufKey, 0)
		verifyPublishedTSAs(ctx, cli, published, expectedTSABinding{binding: binding, authority: authority})

		By("Rotating the TSA certificate and acknowledging the new trust material")
		rotatedAuthority := rotateAndAcknowledgeTSA(ctx, cli, authority)

		By("Checking TUF continues to serve the previous publication", func() {
			httpClient := &http.Client{Timeout: 10 * time.Second}
			Consistently(func(g Gomega, ctx context.Context) {
				current := &rhtasv1.Tuf{}
				g.Expect(cli.Get(ctx, tufKey, current)).To(Succeed())
				g.Expect(current.Generation).To(Equal(published.generation))
				g.Expect(synchronizedTrustRoot(g, current)).To(BeComparableTo(published.status))

				readReferencedVersion := func(path, entry string) int64 {
					metadata := readSignedTUFMetadata(g, ctx, httpClient, current.Status.URL, path)
					g.Expect(metadata.Meta).To(HaveKey(entry), "%s metadata", path)
					return metadata.Meta[entry].Version
				}
				snapshotVersion := readReferencedVersion("timestamp.json", "snapshot.json")
				targetsVersion := readReferencedVersion(fmt.Sprintf("%d.snapshot.json", snapshotVersion), "targets.json")
				g.Expect(targetsVersion).To(Equal(published.status.PublishedTargetsVersion))
			}).WithContext(ctx).WithTimeout(15 * time.Second).WithPolling(time.Second).Should(Succeed())
		})

		By("Freezing the previous chain and publishing the new one under a fresh target name")
		rotationStart := metav1.NewTime(time.Now().UTC().Truncate(time.Second))
		frozen := published.status.Published.Tsa[0].DeepCopy()
		frozen.ValidFor.End = &rotationStart
		rotated := rhtasv1.TrustRootBinding{
			ServiceReference: binding.ServiceReference,
			ValidFor:         &rhtasv1.ValidFor{Start: &rotationStart},
		}

		previousHashes := published.targetHashes[frozen.TargetName]
		applied := setTSABindings(*frozen, rotated)
		Expect(applied).To(HaveLen(2))
		rotated.TargetName = applied[1].TargetName
		Expect(rotated.TargetName).NotTo(BeEmpty())
		Expect(rotated.TargetName).NotTo(Equal(frozen.TargetName))
		published = waitForTUFPublication(ctx, cli, tufKey, published.status.PublishedTargetsVersion)
		verifyPublishedTSAs(ctx, cli, published,
			expectedTSABinding{binding: *frozen, authority: authority},
			expectedTSABinding{binding: rotated, authority: rotatedAuthority},
		)
		Expect(published.targetHashes[frozen.TargetName]).To(Equal(previousHashes))

		By("Removing both TSA bindings")
		setTSABindings()
		published = waitForTUFPublication(ctx, cli, tufKey, published.status.PublishedTargetsVersion)
		Expect(published.targetHashes).NotTo(HaveKey(frozen.TargetName))
		Expect(published.targetHashes).NotTo(HaveKey(rotated.TargetName))
		verifyPublishedTSAs(ctx, cli, published)
	})
})

func rotateAndAcknowledgeTSA(ctx context.Context, cli client.Client, authority *rhtasv1.TimestampAuthority) *rhtasv1.TimestampAuthority {
	GinkgoHelper()
	secret := tsa.CreateSecrets(authority.Namespace, "rotated-tsa-signer")
	Expect(secret).NotTo(BeNil())
	Expect(cli.Create(ctx, secret)).To(Succeed())
	newChain := strings.TrimSpace(string(secret.Data["certificateChain"]))
	Expect(newChain).NotTo(BeEmpty())
	Expect(newChain).NotTo(Equal(strings.TrimSpace(authority.Status.CertificateChain)))

	key := client.ObjectKeyFromObject(authority)
	updateTSA := func(update func(*rhtasv1.TimestampAuthority)) {
		GinkgoHelper()
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current := &rhtasv1.TimestampAuthority{}
			if err := cli.Get(ctx, key, current); err != nil {
				return err
			}
			update(current)
			return cli.Update(ctx, current)
		})).To(Succeed())
	}
	updateTSA(func(current *rhtasv1.TimestampAuthority) {
		secretName := rhtasv1.LocalObjectReference{Name: secret.Name}
		current.Spec.Signer = rhtasv1.TimestampAuthoritySigner{
			Type: rhtasv1.SignerTypeFile,
			CertificateChain: rhtasv1.CertificateChain{
				CertificateChainRef: &rhtasv1.SecretKeySelector{LocalObjectReference: secretName, Key: "certificateChain"},
			},
			File: &rhtasv1.File{
				PrivateKeyRef: rhtasv1.SecretKeySelector{LocalObjectReference: secretName, Key: "leafPrivateKey"},
			},
		}
	})
	Eventually(func(g Gomega, ctx context.Context) {
		current := &rhtasv1.TimestampAuthority{}
		g.Expect(cli.Get(ctx, key, current)).To(Succeed())
		drift := meta.FindStatusCondition(current.Status.Conditions, trustmaterial.TrustMaterialCondition)
		g.Expect(drift).NotTo(BeNil())
		g.Expect(drift.Reason).To(Equal(trustmaterial.ReasonDrifted))
	}).WithContext(ctx).Should(Succeed())

	updateTSA(func(current *rhtasv1.TimestampAuthority) {
		if current.Annotations == nil {
			current.Annotations = map[string]string{}
		}
		current.Annotations[annotations.RefreshTrustMaterial] = "true"
	})
	var rotated *rhtasv1.TimestampAuthority
	Eventually(func(g Gomega, ctx context.Context) {
		current := &rhtasv1.TimestampAuthority{}
		g.Expect(cli.Get(ctx, key, current)).To(Succeed())
		g.Expect(strings.TrimSpace(current.Status.CertificateChain)).To(Equal(newChain))
		g.Expect(meta.IsStatusConditionTrue(current.Status.Conditions, trustmaterial.TrustMaterialCondition)).To(BeTrue())
		g.Expect(meta.IsStatusConditionTrue(current.Status.Conditions, constants.ReadyCondition)).To(BeTrue())
		g.Expect(current.Annotations).NotTo(HaveKey(annotations.RefreshTrustMaterial))
		rotated = current
	}).WithContext(ctx).Should(Succeed())
	return rotated
}

type expectedTSABinding struct {
	binding   rhtasv1.TrustRootBinding
	authority *rhtasv1.TimestampAuthority
}

func verifyPublishedTSAs(ctx context.Context, cli client.Client, published tufPublication, expected ...expectedTSABinding) {
	GinkgoHelper()
	Expect(published.status.Published.Tsa).To(HaveLen(len(expected)))
	snapshot := &rhtasv1.TrustRootSnapshot{}
	authorities := make([]any, 0, len(expected))
	for i, entry := range expected {
		binding, authority := entry.binding, entry.authority
		certificateChain := []byte(authority.Status.CertificateChain)
		Expect(published.targetHashes[binding.TargetName]["sha256"]).NotTo(BeEmpty(), "target %s", binding.TargetName)
		certificates, err := cert.ParseCertsPEM(certificateChain)
		Expect(err).NotTo(HaveOccurred())
		trustedAuthority := trustedTimestampAuthority{URI: authority.Status.URL, ValidFor: binding.ValidFor}
		for _, certificate := range certificates {
			trustedAuthority.CertChain.Certificates = append(trustedAuthority.CertChain.Certificates, tufCertificate{RawBytes: certificate.Raw})
		}
		authorities = append(authorities, BeComparableTo(trustedAuthority))

		secretRef := published.status.Published.Tsa[i].SecretRef
		Expect(secretRef).NotTo(BeNil())
		Expect(secretRef.Key).To(Equal(binding.TargetName))
		if binding.SecretRef != nil {
			Expect(secretRef).To(Equal(binding.SecretRef))
		}
		snapshot.Tsa = append(snapshot.Tsa, rhtasv1.TrustRootBinding{
			TargetName:       binding.TargetName,
			ServiceReference: rhtasv1.ServiceReference{URL: authority.Status.URL},
			SecretRef:        secretRef,
			ValidFor:         binding.ValidFor,
		})
		secret := &v1.Secret{}
		Expect(cli.Get(ctx, client.ObjectKey{Namespace: authority.Namespace, Name: secretRef.Name}, secret)).To(Succeed())
		Expect(secret.Immutable).To(HaveValue(BeTrue()))
		Expect(secret.Data[secretRef.Key]).To(Equal(certificateChain))
	}
	Expect(published.timestampAuthorities).To(ConsistOf(authorities...))
	Expect(published.status.Published).To(BeComparableTo(snapshot))
}

type tufPublication struct {
	generation           int64
	status               *rhtasv1.TrustRootStatus
	targetHashes         map[string]map[string]string
	timestampAuthorities []trustedTimestampAuthority
}

type trustedTimestampAuthority struct {
	URI       string            `json:"uri"`
	ValidFor  *rhtasv1.ValidFor `json:"validFor"`
	CertChain struct {
		Certificates []tufCertificate `json:"certificates"`
	} `json:"certChain"`
}

type tufCertificate struct {
	RawBytes []byte `json:"rawBytes"`
}

func waitForTUFPublication(ctx context.Context, cli client.Client, key client.ObjectKey, previousVersion int64) tufPublication {
	GinkgoHelper()
	httpClient := &http.Client{Timeout: 10 * time.Second}
	var published tufPublication

	Eventually(func(g Gomega, ctx context.Context) {
		instance := &rhtasv1.Tuf{}
		g.Expect(cli.Get(ctx, key, instance)).To(Succeed())
		status := synchronizedTrustRoot(g, instance)
		g.Expect(status.PublishedTargetsVersion).To(BeNumerically(">", previousVersion))

		metadata := readSignedTUFMetadata(g, ctx, httpClient, instance.Status.URL, fmt.Sprintf("%d.targets.json", status.PublishedTargetsVersion))
		g.Expect(metadata.Version).To(Equal(status.PublishedTargetsVersion))
		targetHashes := make(map[string]map[string]string, len(metadata.Targets))
		for name, target := range metadata.Targets {
			targetHashes[name] = target.Hashes
		}
		const trustedRootName = "trusted_root.json"
		rootHash := targetHashes[trustedRootName]["sha256"]
		g.Expect(rootHash).NotTo(BeEmpty(), "missing SHA-256 hash for %s", trustedRootName)

		var root struct {
			TimestampAuthorities []trustedTimestampAuthority `json:"timestampAuthorities"`
		}
		readTUFJSON(g, ctx, httpClient, instance.Status.URL, "targets/"+rootHash+"."+trustedRootName, &root)
		published = tufPublication{
			generation:           instance.Generation,
			status:               status,
			targetHashes:         targetHashes,
			timestampAuthorities: root.TimestampAuthorities,
		}
	}).WithContext(ctx).Should(Succeed())

	return published
}

func synchronizedTrustRoot(g Gomega, instance *rhtasv1.Tuf) *rhtasv1.TrustRootStatus {
	GinkgoHelper()
	synced := meta.FindStatusCondition(instance.Status.Conditions, tufConstants.TrustRootSynced)
	g.Expect(synced).NotTo(BeNil(), "missing %s condition", tufConstants.TrustRootSynced)
	g.Expect(synced.Status).To(Equal(metav1.ConditionTrue), "%s: %s", synced.Reason, synced.Message)
	g.Expect(synced.ObservedGeneration).To(Equal(instance.Generation))
	status := instance.Status.TrustRoot
	g.Expect(status).NotTo(BeNil())
	g.Expect(status.Published).NotTo(BeNil())
	return status
}

type signedTUFMetadata struct {
	Version int64 `json:"version"`
	Meta    map[string]struct {
		Version int64 `json:"version"`
	} `json:"meta"`
	Targets map[string]struct {
		Hashes map[string]string `json:"hashes"`
	} `json:"targets"`
}

func readSignedTUFMetadata(g Gomega, ctx context.Context, httpClient *http.Client, baseURL, path string) signedTUFMetadata {
	GinkgoHelper()
	var metadata struct {
		Signed signedTUFMetadata `json:"signed"`
	}
	readTUFJSON(g, ctx, httpClient, baseURL, path, &metadata)
	return metadata.Signed
}

func readTUFJSON(g Gomega, ctx context.Context, httpClient *http.Client, baseURL, path string, target any) {
	GinkgoHelper()
	g.Expect(baseURL).NotTo(BeEmpty())
	endpoint, err := url.JoinPath(baseURL, path)
	g.Expect(err).NotTo(HaveOccurred())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	g.Expect(err).NotTo(HaveOccurred())
	response, err := httpClient.Do(request)
	g.Expect(err).NotTo(HaveOccurred())
	defer func() { _ = response.Body.Close() }()
	g.Expect(response.StatusCode).To(Equal(http.StatusOK), "GET %s", endpoint)
	g.Expect(json.NewDecoder(response.Body).Decode(target)).To(Succeed(), "decoding %s", endpoint)
}
