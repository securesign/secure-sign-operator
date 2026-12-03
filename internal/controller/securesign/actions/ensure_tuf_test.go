package actions

import (
	"testing"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/state"
	testAction "github.com/securesign/operator/internal/testing/action"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestTufActionDefaultsMissingBindings(t *testing.T) {
	const rekorURL = "https://rekor.example.com/api/v1/timestamp"
	g := NewWithT(t)
	parent := &rhtasv1.Securesign{
		ObjectMeta: metav1.ObjectMeta{Name: "stack", Namespace: "default"},
		Spec: rhtasv1.SecuresignSpec{
			Tuf: rhtasv1.TufSpec{
				Ctlog:  []rhtasv1.TrustRootBinding{{ServiceReference: rhtasv1.ServiceReference{URL: "///trusted-artifact-signer"}}},
				Rekor:  []rhtasv1.TrustRootBinding{{ServiceReference: rhtasv1.ServiceReference{URL: rekorURL}}},
				Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{}},
				Tsa:    []rhtasv1.TrustRootBinding{{ServiceReference: rhtasv1.ServiceReference{}}},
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
		{ServiceReference: rhtasv1.ServiceReference{URL: rekorURL}, TargetName: rhtasv1.TufKeyRekor},
	}))
	g.Expect(child.Spec.Fulcio).To(Equal([]rhtasv1.TrustRootBindingWithOIDC{
		{TrustRootBinding: rhtasv1.TrustRootBinding{ServiceReference: sibling, TargetName: rhtasv1.TufKeyFulcio}},
	}))
	g.Expect(child.Spec.Tsa).To(Equal([]rhtasv1.TrustRootBinding{
		{ServiceReference: sibling, TargetName: rhtasv1.TufKeyTSA},
	}))
	g.Expect(child.Spec.Ctlog).To(Equal([]rhtasv1.TrustRootBinding{
		{ServiceReference: sibling, TargetName: rhtasv1.TufKeyCTFE},
	}))

	version := child.ResourceVersion
	a.Handle(t.Context(), parent)
	g.Expect(c.Get(t.Context(), key, child)).To(Succeed())
	g.Expect(child.ResourceVersion).To(Equal(version))
}

func TestTufActionCopyStatus(t *testing.T) {
	t.Parallel()
	const tufGeneration = 2
	ready := metav1.Condition{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()}
	synchronized := metav1.Condition{
		Type:               tufConstants.TrustRootSynced,
		Status:             metav1.ConditionTrue,
		Reason:             tufConstants.Synchronized,
		ObservedGeneration: tufGeneration,
	}
	staleSync := synchronized
	staleSync.ObservedGeneration = tufGeneration - 1
	syncInProgress := metav1.Condition{
		Type:    tufConstants.TrustRootSynced,
		Status:  metav1.ConditionFalse,
		Reason:  tufConstants.SyncInProgress,
		Message: "Waiting for the sync job",
	}
	syncPending := metav1.Condition{
		Type:    tufConstants.TrustRootSynced,
		Status:  metav1.ConditionUnknown,
		Reason:  state.Pending.String(),
		Message: "Waiting for Rekor",
	}
	creating := metav1.Condition{
		Type:    constants.ReadyCondition,
		Status:  metav1.ConditionFalse,
		Reason:  state.Creating.String(),
		Message: "Waiting for the TUF deployment",
	}
	waitingForSync := metav1.Condition{
		Status:  metav1.ConditionUnknown,
		Reason:  state.Pending.String(),
		Message: "Waiting for TUF trust root synchronization",
	}

	tests := []struct {
		name       string
		conditions []metav1.Condition
		want       metav1.Condition
	}{
		{name: "unready server", conditions: []metav1.Condition{creating, synchronized}, want: creating},
		{name: "sync in progress", conditions: []metav1.Condition{ready, syncInProgress}, want: syncInProgress},
		{name: "sync pending", conditions: []metav1.Condition{ready, syncPending}, want: syncPending},
		{name: "sync missing", conditions: []metav1.Condition{ready}, want: waitingForSync},
		{name: "sync from previous generation", conditions: []metav1.Condition{ready, staleSync}, want: waitingForSync},
		{name: "ready and synchronized", conditions: []metav1.Condition{ready, synchronized}, want: ready},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			ctx := t.Context()
			parent := &rhtasv1.Securesign{ObjectMeta: metav1.ObjectMeta{Name: "stack", Namespace: "default"}}
			parent.SetCondition(metav1.Condition{Type: TufCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()})
			child := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{Generation: tufGeneration},
				Status:     rhtasv1.TufStatus{URL: "https://tuf.example.com", Conditions: tt.conditions},
			}
			c := testAction.FakeClientBuilder().WithObjects(parent.DeepCopy()).WithStatusSubresource(parent).Build()
			a := testAction.PrepareAction(c, NewTufAction()).(*tufAction)
			key := client.ObjectKeyFromObject(parent)

			g.Expect(a.CopyStatus(ctx, child, parent)).To(Equal(testAction.Return()))
			g.Expect(c.Get(ctx, key, parent)).To(Succeed())
			condition := meta.FindStatusCondition(parent.Status.Conditions, TufCondition)
			g.Expect(condition).ToNot(BeNil())
			g.Expect(condition.Status).To(Equal(tt.want.Status))
			g.Expect(condition.Reason).To(Equal(tt.want.Reason))
			g.Expect(condition.Message).To(Equal(tt.want.Message))
			g.Expect(parent.Status.TufStatus.URL).To(Equal(child.Status.URL))

			g.Expect(a.CopyStatus(ctx, child, parent)).To(Equal(testAction.Continue()))
		})
	}
}
