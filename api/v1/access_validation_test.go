package v1

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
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
	)

	asAlice := func(ctx context.Context) context.Context {
		return admission.NewContextWithRequest(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{
				Username: "alice",
				Groups:   []string{"tenants"},
				UID:      "alice-uid",
				Extra:    map[string]authenticationv1.ExtraValue{"scopes.authorization.openshift.io": {"user:info"}},
			},
		}})
	}

	tufWithFulcioRef := func(ns string) *Tuf {
		return &Tuf{
			ObjectMeta: metav1.ObjectMeta{Name: "tuf", Namespace: "tenant"},
			Spec: TufSpec{Fulcio: []TrustRootBindingWithOIDC{{TrustRootBinding: TrustRootBinding{
				ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "fulcio", Namespace: ns}},
			}}}},
		}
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
	})

	Context("service references", func() {
		var validator *accessValidator[*Tuf]
		BeforeEach(func() { validator = &accessValidator[*Tuf]{client: cl} })

		It("allows same-namespace refs without a SubjectAccessReview", func(ctx SpecContext) {
			_, err := validator.ValidateCreate(asAlice(ctx), tufWithFulcioRef("tenant"))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(BeEmpty())
		})

		It("rejects cross-namespace refs the user cannot get", func(ctx SpecContext) {
			_, err := validator.ValidateCreate(asAlice(ctx), tufWithFulcioRef("other"))
			Expect(err).To(MatchError(ContainSubstring(`user "alice" is not allowed to get fulcios in namespace "other"`)))
			Expect(sars).To(HaveLen(1))
			Expect(sars[0].Spec.User).To(Equal("alice"))
			Expect(sars[0].Spec.Groups).To(Equal([]string{"tenants"}))
			Expect(sars[0].Spec.UID).To(Equal("alice-uid"))
			Expect(sars[0].Spec.Extra).To(Equal(map[string]authorizationv1.ExtraValue{"scopes.authorization.openshift.io": {"user:info"}}))
			Expect(*sars[0].Spec.ResourceAttributes).To(Equal(authorizationv1.ResourceAttributes{
				Verb: "get", Group: GroupVersion.Group, Resource: "fulcios", Namespace: "other",
			}))
		})

		It("allows cross-namespace refs the user can get", func(ctx SpecContext) {
			allowed = true
			_, err := validator.ValidateCreate(asAlice(ctx), tufWithFulcioRef("other"))
			Expect(err).ToNot(HaveOccurred())
			Expect(sars).To(HaveLen(1))
		})

		It("checks unchanged cross-namespace refs on update", func(ctx SpecContext) {
			_, err := validator.ValidateUpdate(asAlice(ctx), tufWithFulcioRef("other"), tufWithFulcioRef("other"))
			Expect(err).To(MatchError(ContainSubstring(`fulcios in namespace "other"`)))
			Expect(sars).To(HaveLen(1))
		})

		It("fails closed without an admission request", func(ctx SpecContext) {
			_, err := validator.ValidateCreate(ctx, tufWithFulcioRef("other"))
			Expect(apierrors.IsInternalError(err)).To(BeTrue())
		})

		It("fails closed when the SubjectAccessReview fails", func(ctx SpecContext) {
			allowed = true
			sarErr = errors.New("apiserver unavailable")
			_, err := validator.ValidateCreate(asAlice(ctx), tufWithFulcioRef("other"))
			Expect(apierrors.IsInternalError(err)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring("apiserver unavailable")))
		})
	})

	It("requires update on Trillians in the referenced namespace", func(ctx SpecContext) {
		r := &Rekor{ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: "tenant"}}
		r.Spec.Trillian.Ref = &ServiceReferenceRef{Name: "trillian", Namespace: "shared"}
		_, err := (&accessValidator[*Rekor]{client: cl}).ValidateCreate(asAlice(ctx), r)
		Expect(err).To(MatchError(ContainSubstring(`user "alice" is not allowed to update trillians in namespace "shared"`)))
		Expect(sars).To(HaveLen(1))
		Expect(*sars[0].Spec.ResourceAttributes).To(Equal(authorizationv1.ResourceAttributes{
			Verb: "update", Group: GroupVersion.Group, Resource: "trillians", Namespace: "shared",
		}))
	})

	It("checks an unchanged cross-namespace Trillian on update", func(ctx SpecContext) {
		c := func() *CTlog {
			c := &CTlog{ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: "tenant"}}
			c.Spec.Trillian.Ref = &ServiceReferenceRef{Name: "trillian", Namespace: "shared"}
			return c
		}
		_, err := (&accessValidator[*CTlog]{client: cl}).ValidateUpdate(asAlice(ctx), c(), c())
		Expect(err).To(MatchError(ContainSubstring(`update trillians in namespace "shared"`)))
		Expect(sars).To(HaveLen(1))
	})

	It("collects nested Securesign checks", func() {
		s := &Securesign{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "tenant"}}
		s.Spec.Rekor.Trillian.Ref = &ServiceReferenceRef{Name: "t", Namespace: "x"}
		s.Spec.Tuf.Rekor = []TrustRootBinding{{ServiceReference: ServiceReference{Ref: &ServiceReferenceRef{Name: "r", Namespace: "x"}}}}
		s.Spec.Ctlog.Fulcio.Ref = &ServiceReferenceRef{Name: "f", Namespace: "tenant"}
		checks := s.accessChecks()
		resources := make([]string, 0, len(checks))
		for _, c := range checks {
			resources = append(resources, c.attrs.Resource)
		}
		Expect(resources).To(ConsistOf("trillians", "rekors"))
	})
})
