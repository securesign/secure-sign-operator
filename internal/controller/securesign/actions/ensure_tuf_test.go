package actions

import (
	"testing"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	testAction "github.com/securesign/operator/internal/testing/action"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestTufActionDefaultsMissingBindings(t *testing.T) {
	g := NewWithT(t)
	parent := &rhtasv1.Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "stack", Namespace: "default"},
		Spec: rhtasv1.SecuresignSpec{
			Tuf: rhtasv1.TufSpec{
				Ctlog:  []rhtasv1.TrustRootBinding{{}},
				Rekor:  []rhtasv1.TrustRootBinding{{}},
				Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{}},
				Tsa:    []rhtasv1.TrustRootBinding{{}},
			},
			TimestampAuthority: &rhtasv1.TimestampAuthoritySpec{},
		},
	}
	c := testAction.FakeClientBuilder().WithObjects(parent.DeepCopy()).WithStatusSubresource(parent).Build()
	a := testAction.PrepareAction(c, NewTufAction())
	a.Handle(t.Context(), parent)

	child := &rhtasv1.Tuf{}
	key := client.ObjectKeyFromObject(parent)
	g.Expect(c.Get(t.Context(), key, child)).To(Succeed())
	sibling := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: parent.Name, Namespace: parent.Namespace}}
	g.Expect(child.Spec.Rekor).To(Equal([]rhtasv1.TrustRootBinding{
		{ServiceReference: sibling, TargetName: "rekor.pub"},
	}))
	g.Expect(child.Spec.Fulcio).To(Equal([]rhtasv1.TrustRootBindingWithOIDC{
		{TrustRootBinding: rhtasv1.TrustRootBinding{ServiceReference: sibling, TargetName: "fulcio_v1.crt.pem"}},
	}))
	g.Expect(child.Spec.Tsa).To(Equal([]rhtasv1.TrustRootBinding{
		{ServiceReference: sibling, TargetName: "tsa.certchain.pem"},
	}))
	g.Expect(child.Spec.Ctlog).To(Equal([]rhtasv1.TrustRootBinding{
		{ServiceReference: sibling, TargetName: "ctfe.pub"},
	}))

	version := child.ResourceVersion
	a.Handle(t.Context(), parent)
	g.Expect(c.Get(t.Context(), key, child)).To(Succeed())
	g.Expect(child.ResourceVersion).To(Equal(version))
}
