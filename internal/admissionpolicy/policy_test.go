package admissionpolicy

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	testenvhelper "github.com/securesign/operator/internal/testing/envtest"
	arv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

const (
	tenantNS = "tenant"
	otherNS  = "other"
)

func ref(ns string) rhtasv1.ServiceReference {
	return rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "target", Namespace: ns}}
}

func TestReferenceAccessPolicy(t *testing.T) {
	g := NewWithT(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	g.Expect(rhtasv1.AddToScheme(scheme.Scheme)).To(Succeed())
	testEnv := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: testenvhelper.FindBinaryAssetsDir(),
		Scheme:                scheme.Scheme,
	}
	cfg, err := testEnv.Start()
	g.Expect(err).ToNot(HaveOccurred())
	defer func() {
		cancel()
		g.Expect(testEnv.Stop()).To(Succeed())
	}()

	admin, err := client.New(cfg, client.Options{Scheme: scheme.Scheme})
	g.Expect(err).ToNot(HaveOccurred())

	as := func(user string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user}
		cl, err := client.New(c, client.Options{Scheme: scheme.Scheme})
		g.Expect(err).ToNot(HaveOccurred())
		return cl
	}

	for _, ns := range []string{tenantNS, otherNS} {
		g.Expect(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
	}
	grant := func(user, ns string, verb string, resources ...string) {
		role := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: user, Namespace: ns},
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{rhtasv1.GroupVersion.Group}, Resources: resources, Verbs: []string{verb},
			}},
		}
		g.Expect(admin.Create(ctx, role)).To(Succeed())
		g.Expect(admin.Create(ctx, &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: user, Namespace: ns},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: user},
			Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: user}},
		})).To(Succeed())
	}
	// every tenant user may manage RHTAS resources in its own namespace
	for _, u := range []string{"alice", "bob", "carol"} {
		grant(u, tenantNS, "*", "*")
	}
	grant("dave", tenantNS, "create", "tufs")
	grant("bob", otherNS, "get", "fulcios", "rekors", "tufs", "ctlogs", "timestampauthorities", "trillians")
	grant("carol", otherNS, "update", "trillians")

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme.Scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		Cache:   cache.Options{ByObject: CacheByObject()},
		Client:  client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&apiextensionsv1.CustomResourceDefinition{}}}},
	})
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(SetupWithManager(mgr)).To(Succeed())
	go func() {
		if err := mgr.Start(ctx); err != nil {
			t.Errorf("manager: %v", err)
		}
	}()

	dryRun := client.DryRunAll

	tuf := func(ns string) *rhtasv1.Tuf {
		t := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: tenantNS}}
		t.Spec.Fulcio = []rhtasv1.TrustRootBindingWithOIDC{{TrustRootBinding: rhtasv1.TrustRootBinding{ServiceReference: ref(ns)}}}
		return t
	}

	// the policy is enforced asynchronously after creation
	g.Eventually(func() error {
		return as("alice").Create(ctx, tuf(otherNS), dryRun)
	}).WithTimeout(30 * time.Second).WithPolling(200 * time.Millisecond).Should(MatchError(ContainSubstring("is not allowed to get fulcios")))

	denied := func(err error, substr string) {
		g.Expect(apierrors.IsForbidden(err)).To(BeTrue(), "expected Forbidden, got %v", err)
		g.Expect(err).To(MatchError(ContainSubstring(substr)))
	}

	t.Run("same-namespace refs need no access", func(t *testing.T) {
		g := NewWithT(t)
		g.Expect(as("dave").Create(ctx, tuf(tenantNS), dryRun)).To(Succeed())
	})

	t.Run("absent refs need no access", func(t *testing.T) {
		g := NewWithT(t)
		noRefs := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: tenantNS}}
		g.Expect(as("dave").Create(ctx, noRefs, dryRun)).To(Succeed())
	})

	t.Run("many same-namespace refs stay within the cost budget", func(t *testing.T) {
		g := NewWithT(t)
		crd := &apiextensionsv1.CustomResourceDefinition{}
		g.Expect(admin.Get(ctx, client.ObjectKey{Name: tufs.crdName()}, crd)).To(Succeed())
		for _, v := range crd.Spec.Versions {
			if v.Name != rhtasv1.GroupVersion.Version {
				continue
			}
			spec := v.Schema.OpenAPIV3Schema.Properties["spec"]
			fulcio := spec.Properties["fulcio"]
			fulcio.MaxItems = ptr.To(int64(64))
			spec.Properties["fulcio"] = fulcio
		}
		g.Expect(admin.Update(ctx, crd)).To(Succeed())

		many := tuf(tenantNS)
		for range 63 {
			many.Spec.Fulcio = append(many.Spec.Fulcio, many.Spec.Fulcio[0])
		}
		g.Eventually(func() error {
			return as("dave").Create(ctx, many, dryRun)
		}).WithTimeout(30 * time.Second).WithPolling(500 * time.Millisecond).Should(Succeed())
	})

	t.Run("cross-namespace ref requires get", func(t *testing.T) {
		g := NewWithT(t)
		denied(as("alice").Create(ctx, tuf(otherNS), dryRun),
			`user alice is not allowed to get fulcios in the namespace referenced by spec.fulcio[*].ref`)
		g.Expect(as("bob").Create(ctx, tuf(otherNS), dryRun)).To(Succeed())
	})

	t.Run("update checks refs too", func(t *testing.T) {
		g := NewWithT(t)
		g.Expect(admin.Create(ctx, tuf(otherNS))).To(Succeed())
		defer func() { g.Expect(admin.Delete(ctx, tuf(otherNS))).To(Succeed()) }()

		current := &rhtasv1.Tuf{}
		g.Expect(as("alice").Get(ctx, client.ObjectKey{Namespace: tenantNS, Name: "tuf"}, current)).To(Succeed())
		current.Labels = map[string]string{"touched": "true"}
		denied(as("alice").Update(ctx, current, dryRun), "spec.fulcio[*].ref")
		g.Expect(as("bob").Update(ctx, current, dryRun)).To(Succeed())
	})

	t.Run("trillian ref requires update", func(t *testing.T) {
		g := NewWithT(t)
		rekor := &rhtasv1.Rekor{ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: tenantNS}}
		rekor.Spec.Trillian = ref(otherNS)
		denied(as("alice").Create(ctx, rekor.DeepCopy(), dryRun), "update trillians")
		denied(as("bob").Create(ctx, rekor.DeepCopy(), dryRun), "update trillians")
		g.Expect(as("carol").Create(ctx, rekor.DeepCopy(), dryRun)).To(Succeed())
	})

	t.Run("monitoring tuf ref requires get", func(t *testing.T) {
		g := NewWithT(t)
		ctlog := &rhtasv1.CTlog{ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: tenantNS}}
		ctlog.Spec.Logs = []rhtasv1.CTLogConfig{{Prefix: "trusted-artifact-signer", Active: ptr.To(true)}}
		ctlog.Spec.Monitoring.Tuf = ref(otherNS)
		denied(as("alice").Create(ctx, ctlog.DeepCopy(), dryRun), "spec.monitoring.tuf.ref")
		g.Expect(as("bob").Create(ctx, ctlog.DeepCopy(), dryRun)).To(Succeed())
	})

	t.Run("fulcio and console refs", func(t *testing.T) {
		g := NewWithT(t)
		fulcio := &rhtasv1.Fulcio{ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: tenantNS}}
		fulcio.Spec.Config.OIDCIssuers = []rhtasv1.OIDCIssuer{{Issuer: "https://issuer.example", ClientID: "c", Type: "email"}}
		fulcio.Spec.Signer.CertificateChain.OrganizationName = "org"
		fulcio.Spec.Ctlog = ref(otherNS)
		denied(as("alice").Create(ctx, fulcio.DeepCopy(), dryRun), "get ctlogs")
		g.Expect(as("bob").Create(ctx, fulcio.DeepCopy(), dryRun)).To(Succeed())

		console := &rhtasv1.Console{ObjectMeta: metav1.ObjectMeta{Name: "console", Namespace: tenantNS}}
		console.Spec.UI.Rekor = ref(otherNS)
		denied(as("alice").Create(ctx, console.DeepCopy(), dryRun), "spec.ui.rekor.ref")
		g.Expect(as("bob").Create(ctx, console.DeepCopy(), dryRun)).To(Succeed())
	})

	t.Run("securesign embedded component refs", func(t *testing.T) {
		g := NewWithT(t)
		securesign := func() *rhtasv1.Securesign {
			s := &rhtasv1.Securesign{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: tenantNS}}
			s.Spec.Fulcio.Config.OIDCIssuers = []rhtasv1.OIDCIssuer{{Issuer: "https://issuer.example", ClientID: "c", Type: "email"}}
			s.Spec.Fulcio.Signer.CertificateChain.OrganizationName = "org"
			s.Spec.Ctlog.Logs = []rhtasv1.CTLogConfig{{Prefix: "trusted-artifact-signer", Active: ptr.To(true)}}
			return s
		}

		s := securesign()
		s.Spec.Rekor.Trillian = ref(otherNS)
		denied(as("bob").Create(ctx, s.DeepCopy(), dryRun), "spec.rekor.trillian.ref")
		g.Expect(as("carol").Create(ctx, s.DeepCopy(), dryRun)).To(Succeed())

		s = securesign()
		s.Spec.Tuf.Rekor = []rhtasv1.TrustRootBinding{{ServiceReference: ref(otherNS)}}
		denied(as("alice").Create(ctx, s.DeepCopy(), dryRun), "spec.tuf.rekor[*].ref")
		g.Expect(as("bob").Create(ctx, s.DeepCopy(), dryRun)).To(Succeed())
	})

	t.Run("each policy and binding is owned by the CRD it guards", func(t *testing.T) {
		g := NewWithT(t)
		for _, p := range policies {
			for _, obj := range []client.Object{&arv1.ValidatingAdmissionPolicy{}, &arv1.ValidatingAdmissionPolicyBinding{}} {
				g.Expect(admin.Get(ctx, client.ObjectKey{Name: p.name()}, obj)).To(Succeed())
				g.Expect(obj.GetOwnerReferences()).To(HaveLen(1))
				g.Expect(obj.GetOwnerReferences()[0].Kind).To(Equal("CustomResourceDefinition"))
				g.Expect(obj.GetOwnerReferences()[0].Name).To(Equal(p.crdName()))
			}
		}
	})

	t.Run("policy objects are restored after deletion", func(t *testing.T) {
		g := NewWithT(t)
		name := tufs.name()
		for _, obj := range []client.Object{&arv1.ValidatingAdmissionPolicyBinding{}, &arv1.ValidatingAdmissionPolicy{}} {
			obj.SetName(name)
			g.Expect(admin.Delete(ctx, obj)).To(Succeed())
			g.Eventually(func() error {
				return admin.Get(ctx, client.ObjectKey{Name: name}, obj)
			}).WithTimeout(30 * time.Second).WithPolling(200 * time.Millisecond).Should(Succeed())
		}
		g.Eventually(func() error {
			return as("alice").Create(ctx, tuf(otherNS), dryRun)
		}).WithTimeout(30 * time.Second).WithPolling(200 * time.Millisecond).Should(MatchError(ContainSubstring("is not allowed to get fulcios")))
	})
}
