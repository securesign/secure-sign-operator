package v1

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

var _ = Describe("accessValidator", func() {
	var (
		sars    []authorizationv1.SubjectAccessReview
		allowed bool
		sarErr  error
		cl      client.Client
		ctx     context.Context
	)

	tufWithFulcioRef := func(ns string) *Tuf {
		return &Tuf{
			ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: "tenant"},
			Spec: TufSpec{Fulcio: []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{
				ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "fulcio", Namespace: ns}},
			}}}},
		}
	}

	fulcioWithServiceMonitor := func(enabled bool) *Fulcio {
		f := &Fulcio{ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "tenant"}}
		f.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(enabled)
		return f
	}

	BeforeEach(func() {
		sars = nil
		allowed = false
		sarErr = nil
		scheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
		cl = fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				sar := obj.(*authorizationv1.SubjectAccessReview)
				sars = append(sars, *sar)
				sar.Status.Allowed = allowed
				return sarErr
			},
		}).Build()
		ctx = admission.NewContextWithRequest(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{
				Username: "alice",
				Groups:   []string{"tenants"},
				UID:      "alice-uid",
				Extra:    map[string]authenticationv1.ExtraValue{"scopes.authorization.openshift.io": {"user:info"}},
			},
		}})
	})

	Context("service references", func() {
		var validator *accessValidator[*Tuf]
		BeforeEach(func() { validator = &accessValidator[*Tuf]{client: cl} })

		It("allows same-namespace refs without a SubjectAccessReview", func() {
			_, err := validator.ValidateCreate(ctx, tufWithFulcioRef("tenant"))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(BeEmpty())
		})

		It("rejects cross-namespace refs the user cannot get", func() {
			_, err := validator.ValidateCreate(ctx, tufWithFulcioRef("other"))
			Expect(err).To(MatchError(ContainSubstring(`user "alice" is not allowed to get fulcios other/fulcio`)))
			Expect(sars).To(HaveLen(1))
			Expect(sars[0].Spec.User).To(Equal("alice"))
			Expect(sars[0].Spec.Groups).To(Equal([]string{"tenants"}))
			Expect(sars[0].Spec.UID).To(Equal("alice-uid"))
			Expect(sars[0].Spec.Extra).To(Equal(map[string]authorizationv1.ExtraValue{"scopes.authorization.openshift.io": {"user:info"}}))
			Expect(*sars[0].Spec.ResourceAttributes).To(Equal(authorizationv1.ResourceAttributes{
				Verb: "get", Group: GroupVersion.Group, Resource: "fulcios", Namespace: "other", Name: "fulcio",
			}))
		})

		It("allows cross-namespace refs the user can get", func() {
			allowed = true
			_, err := validator.ValidateCreate(ctx, tufWithFulcioRef("other"))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(HaveLen(1))
		})

		It("skips unchanged cross-namespace refs on update", func() {
			_, err := validator.ValidateUpdate(ctx, tufWithFulcioRef("other"), tufWithFulcioRef("other"))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(BeEmpty())
		})

		It("checks changed cross-namespace refs on update", func() {
			_, err := validator.ValidateUpdate(ctx, tufWithFulcioRef("tenant"), tufWithFulcioRef("other"))
			Expect(err).To(HaveOccurred())
		})

		It("checks a ref whose name changed on update", func() {
			renamed := tufWithFulcioRef("other")
			renamed.Spec.Fulcio[0].Ref.Name = "fulcio-2"
			_, err := validator.ValidateUpdate(ctx, tufWithFulcioRef("other"), renamed)
			Expect(err).To(MatchError(ContainSubstring("fulcios other/fulcio-2")))
		})

		It("fails closed without an admission request", func() {
			_, err := validator.ValidateCreate(context.Background(), tufWithFulcioRef("other"))
			Expect(err).To(HaveOccurred())
		})

		It("fails closed when the SubjectAccessReview fails", func() {
			allowed = true
			sarErr = errors.New("apiserver unavailable")
			_, err := validator.ValidateCreate(ctx, tufWithFulcioRef("other"))
			Expect(err).To(MatchError(ContainSubstring("apiserver unavailable")))
		})
	})

	Context("service monitors", func() {
		var validator *accessValidator[*Fulcio]
		BeforeEach(func() { validator = &accessValidator[*Fulcio]{client: cl} })

		It("does not check a disabled ServiceMonitor", func() {
			_, err := validator.ValidateCreate(ctx, fulcioWithServiceMonitor(false))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(BeEmpty())
		})

		It("rejects enabling a ServiceMonitor the user cannot create", func() {
			_, err := validator.ValidateCreate(ctx, fulcioWithServiceMonitor(true))
			Expect(err).To(MatchError(ContainSubstring(`user "alice" is not allowed to create servicemonitors tenant`)))
			Expect(*sars[0].Spec.ResourceAttributes).To(Equal(authorizationv1.ResourceAttributes{
				Verb: "create", Group: "monitoring.coreos.com", Resource: "servicemonitors", Namespace: "tenant",
			}))
			Expect(sars).To(HaveLen(2))
			Expect(sars[1].Spec.ResourceAttributes.Verb).To(Equal("patch"))
		})

		It("allows enabling a ServiceMonitor the user can create", func() {
			allowed = true
			_, err := validator.ValidateCreate(ctx, fulcioWithServiceMonitor(true))
			Expect(err).ToNot(HaveOccurred())
		})

		It("skips an already enabled ServiceMonitor on update", func() {
			_, err := validator.ValidateUpdate(ctx, fulcioWithServiceMonitor(true), fulcioWithServiceMonitor(true))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(BeEmpty())
		})

		It("checks a newly enabled tlog monitor even when the ServiceMonitor was already enabled", func() {
			r := func(tlog bool) *Rekor {
				r := &Rekor{ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "tenant"}}
				r.Spec.Monitoring.ServiceMonitor.Enabled = ptr.To(true)
				r.Spec.Monitoring.TLog.Enabled = ptr.To(tlog)
				return r
			}
			_, err := (&accessValidator[*Rekor]{client: cl}).ValidateUpdate(ctx, r(false), r(true))
			Expect(err).To(MatchError(ContainSubstring("spec.monitoring.tlog.enabled")))
			Expect(sars).To(HaveLen(2))
		})
	})

	It("requires update on a cross-namespace Trillian", func() {
		r := &Rekor{ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "tenant"}}
		r.Spec.Trillian.Ref = &ServiceReferenceRef{Name: "trillian", Namespace: "shared"}
		_, err := (&accessValidator[*Rekor]{client: cl}).ValidateCreate(ctx, r)
		Expect(err).To(MatchError(ContainSubstring(`user "alice" is not allowed to update trillians shared/trillian`)))
	})

	It("collects nested Securesign checks", func() {
		s := &Securesign{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "tenant"}}
		s.Spec.Rekor.Trillian.Ref = &ServiceReferenceRef{Name: "t", Namespace: "x"}
		s.Spec.Tuf.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "r", Namespace: "x"}}}}
		s.Spec.Ctlog.Fulcio.Ref = &ServiceReferenceRef{Name: "f", Namespace: "tenant"}
		s.Spec.TimestampAuthority = &TimestampAuthoritySpec{}
		s.Spec.TimestampAuthority.Monitoring.ServiceMonitor.Enabled = ptr.To(true)
		checks := s.accessChecks()
		resources := make([]string, 0, len(checks))
		for _, c := range checks {
			resources = append(resources, c.attrs.Resource)
		}
		Expect(resources).To(ConsistOf("trillians", "rekors", "servicemonitors", "servicemonitors"))
	})
})
