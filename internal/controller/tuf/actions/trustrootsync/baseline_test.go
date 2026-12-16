package trustrootsync

import (
	"testing"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/state"
	testAction "github.com/securesign/operator/internal/testing/action"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func legacyTuf(names ...string) *rhtasv1.Tuf {
	return readyTuf("test", func(instance *rhtasv1.Tuf) {
		instance.Status.TrustRoot = nil
		instance.SetCondition(metav1.Condition{
			Type: tufConstants.RepositoryCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String(),
		})
		for _, name := range names {
			instance.Status.Keys = append(instance.Status.Keys, rhtasv1.TufKeyStatus{
				Name: name,
				SecretRef: &rhtasv1.SecretKeySelector{
					LocalObjectReference: rhtasv1.LocalObjectReference{Name: "legacy-keys"}, Key: name,
				},
			})
			instance.SetCondition(metav1.Condition{Type: name, Status: metav1.ConditionTrue, Reason: state.Ready.String()})
		}
	})
}

func TestBaselineAction_CanHandle(t *testing.T) {
	t.Parallel()
	baseline := NewBaselineAction()
	tests := []struct {
		name   string
		mutate func(*rhtasv1.Tuf)
	}{
		{"ready v1 repository without a baseline", nil},
		{"repository not initialized", func(tuf *rhtasv1.Tuf) {
			meta.RemoveStatusCondition(&tuf.Status.Conditions, tufConstants.RepositoryCondition)
		}},
		{"repository not migrated", func(tuf *rhtasv1.Tuf) {
			delete(tuf.Annotations, tufConstants.RepositoryVersionAnnotation)
		}},
		{"Tuf not ready", func(tuf *rhtasv1.Tuf) {
			meta.RemoveStatusCondition(&tuf.Status.Conditions, constants.ReadyCondition)
		}},
		{"baseline already recorded", func(tuf *rhtasv1.Tuf) {
			tuf.Status.TrustRoot = &rhtasv1.TrustRootStatus{}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			instance := legacyTuf()
			if tt.mutate != nil {
				tt.mutate(instance)
			}
			NewWithT(t).Expect(baseline.CanHandle(t.Context(), instance)).To(Equal(tt.mutate == nil))
		})
	}
}

func TestBaselineAction_PublishesMatchingLegacyBindings(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	ctx := t.Context()
	instance := legacyTuf(rhtasv1.TufKeyRekor, rhtasv1.TufKeyCTFE, rhtasv1.TufKeyFulcio, rhtasv1.TufKeyTSA)
	futureService := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: "future", Namespace: "services"}}
	instance.Spec.Rekor = []rhtasv1.TrustRootBinding{
		fixedRekorBinding(),
		{TargetName: "future-rekor.pub", ServiceReference: futureService},
	}
	instance.Spec.Ctlog = []rhtasv1.TrustRootBinding{{
		ServiceReference: rhtasv1.ServiceReference{URL: "https://ctlog.example.com/log"},
		SecretRef:        instance.Status.Keys[1].SecretRef.DeepCopy(),
	}}
	instance.Spec.Fulcio = []rhtasv1.TrustRootBindingWithOIDC{{}}
	instance.Spec.Tsa = []rhtasv1.TrustRootBinding{{TargetName: "another-tsa.pem", ServiceReference: futureService}}
	fulcio := &rhtasv1.Fulcio{ObjectMeta: metav1.ObjectMeta{Name: "fulcio", Namespace: "services"}}
	fulcio.Status.URL = "https://fulcio.example.com"
	fulcio.Spec.Config.OIDCIssuers = []rhtasv1.OIDCIssuer{{IssuerURL: "https://issuer.example.com"}}
	fulcio.SetCondition(metav1.Condition{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()})
	legacyKeys := instance.Status.DeepCopy().Keys

	cli := setupDetectSyncDriftAction(instance, fulcio).Client
	baseline := testAction.PrepareAction(cli, NewBaselineAction())
	key := client.ObjectKeyFromObject(instance)
	result := baseline.Handle(ctx, instance)
	g.Expect(result).NotTo(BeNil())
	g.Expect(result.Err).To(MatchError(ContainSubstring("missing secret ref or sibling ref")))

	current := &rhtasv1.Tuf{}
	g.Expect(cli.Get(ctx, key, current)).To(Succeed())
	g.Expect(current.Status.TrustRoot).To(BeNil())
	g.Expect(current.Status.Keys).To(Equal(legacyKeys))

	current.Spec.Fulcio[0].TargetName = rhtasv1.TufKeyFulcio
	current.Spec.Fulcio[0].Ref = &rhtasv1.ServiceReferenceRef{Name: fulcio.Name, Namespace: fulcio.Namespace}
	g.Expect(cli.Update(ctx, current)).To(Succeed())
	g.Expect(baseline.Handle(ctx, current)).To(Equal(testAction.Return()))

	g.Expect(cli.Get(ctx, key, current)).To(Succeed())
	g.Expect(current.Status.TrustRoot).NotTo(BeNil())
	wantRekor := fixedRekorBinding()
	wantRekor.SecretRef = legacyKeys[0].SecretRef
	g.Expect(current.Status.TrustRoot.Published).To(Equal(&rhtasv1.TrustRootSnapshot{
		Rekor: []rhtasv1.TrustRootBinding{wantRekor},
		Ctlog: []rhtasv1.TrustRootBinding{{
			TargetName:       rhtasv1.TufKeyCTFE,
			ServiceReference: rhtasv1.ServiceReference{URL: "https://ctlog.example.com/log"},
			SecretRef:        legacyKeys[1].SecretRef,
		}},
		Fulcio: []rhtasv1.TrustRootBindingWithOIDC{{
			TrustRootBinding: rhtasv1.TrustRootBinding{
				TargetName:       rhtasv1.TufKeyFulcio,
				ServiceReference: rhtasv1.ServiceReference{URL: fulcio.Status.URL},
				SecretRef:        legacyKeys[2].SecretRef,
			},
			OIDCIssuers: []string{"https://issuer.example.com"},
		}},
	}))
	g.Expect(current.Status.Keys).To(BeEmpty())
	for _, key := range legacyKeys {
		g.Expect(meta.FindStatusCondition(current.Status.Conditions, key.Name)).To(BeNil())
	}
	synced := meta.FindStatusCondition(current.Status.Conditions, tufConstants.TrustRootSynced)
	g.Expect(synced).NotTo(BeNil())
	g.Expect(synced.Status).To(Equal(metav1.ConditionUnknown))
	g.Expect(synced.ObservedGeneration).To(Equal(instance.Generation))
	g.Expect(baseline.CanHandle(ctx, current)).To(BeFalse())
}

func TestBaselineAction_OmittedBindingDoesNotScheduleRemoval(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	ctx := t.Context()
	instance := legacyTuf(rhtasv1.TufKeyRekor)
	rekor := &rhtasv1.Rekor{ObjectMeta: metav1.ObjectMeta{Name: "rekor", Namespace: instance.Namespace}}
	rekor.Status.URL = "https://rekor.example.com"
	rekor.SetCondition(metav1.Condition{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()})
	secret := rekorSecret(instance.Namespace)
	secret.Name = instance.Status.Keys[0].SecretRef.Name
	detect := setupDetectSyncDriftAction(instance, rekor, secret)
	baseline := testAction.PrepareAction(detect.Client, NewBaselineAction())
	g.Expect(baseline.Handle(ctx, instance)).To(Equal(testAction.Return()))

	current := &rhtasv1.Tuf{}
	key := client.ObjectKeyFromObject(instance)
	g.Expect(detect.Client.Get(ctx, key, current)).To(Succeed())
	g.Expect(current.Status.TrustRoot).NotTo(BeNil())
	g.Expect(current.Status.TrustRoot.Published).To(Equal(&rhtasv1.TrustRootSnapshot{}))
	g.Expect(detect.CanHandle(ctx, current)).To(BeTrue())
	g.Expect(detect.Handle(ctx, current)).To(Equal(testAction.Return()))
	g.Expect(detect.Client.Get(ctx, key, current)).To(Succeed())
	g.Expect(meta.IsStatusConditionTrue(current.Status.Conditions, tufConstants.TrustRootSynced)).To(BeTrue())
	err := detect.Client.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: syncJobName}, &batchv1.Job{})
	g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
}

func TestBaselineAction_FixedBindingDoesNotDiscoverEndpointsOrIssuers(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	ctx := t.Context()
	instance := legacyTuf(rhtasv1.TufKeyRekor, rhtasv1.TufKeyFulcio)
	rekor := fixedRekorBinding()
	rekor.SecretRef = instance.Status.Keys[0].SecretRef.DeepCopy()
	instance.Spec.Rekor = []rhtasv1.TrustRootBinding{rekor}
	instance.Spec.Fulcio = []rhtasv1.TrustRootBindingWithOIDC{{TrustRootBinding: rhtasv1.TrustRootBinding{
		TargetName:       rhtasv1.TufKeyFulcio,
		ServiceReference: rhtasv1.ServiceReference{URL: "https://fulcio.example.com"},
		SecretRef:        instance.Status.Keys[1].SecretRef.DeepCopy(),
	}}}
	cli := setupDetectSyncDriftAction(instance).Client
	baseline := testAction.PrepareAction(cli, NewBaselineAction())
	g.Expect(baseline.Handle(ctx, instance)).To(Equal(testAction.Return()))

	current := &rhtasv1.Tuf{}
	g.Expect(cli.Get(ctx, client.ObjectKeyFromObject(instance), current)).To(Succeed())
	g.Expect(current.Status.TrustRoot).NotTo(BeNil())
	g.Expect(current.Status.TrustRoot.Published).NotTo(BeNil())
	g.Expect(current.Status.TrustRoot.Published.Rekor).To(Equal(instance.Spec.Rekor))
	g.Expect(current.Status.TrustRoot.Published.Fulcio).To(Equal(instance.Spec.Fulcio))
}

func TestBaselineAction_KeepsLegacyStatusOnResolutionFailure(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	ctx := t.Context()
	instance := legacyTuf(rhtasv1.TufKeyCTFE)
	instance.Spec.Ctlog = []rhtasv1.TrustRootBinding{{
		TargetName:       rhtasv1.TufKeyCTFE,
		ServiceReference: rhtasv1.ServiceReference{URL: "///trusted-artifact-signer"},
		SecretRef:        instance.Status.Keys[0].SecretRef.DeepCopy(),
	}}
	ctlog := &rhtasv1.CTlog{ObjectMeta: metav1.ObjectMeta{Name: "ctlog", Namespace: instance.Namespace}}
	ctlog.Status.URL = "https://ctlog.example.com/log"
	ctlog.SetCondition(metav1.Condition{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()})
	cli := setupDetectSyncDriftAction(instance, ctlog).Client
	baseline := testAction.PrepareAction(cli, NewBaselineAction())
	legacyKeys := instance.Status.DeepCopy().Keys
	result := baseline.Handle(ctx, instance)
	g.Expect(result).NotTo(BeNil())
	g.Expect(result.Err).To(MatchError(ContainSubstring("binding requires an explicit service reference or URL with a hostname")))

	current := &rhtasv1.Tuf{}
	g.Expect(cli.Get(ctx, client.ObjectKeyFromObject(instance), current)).To(Succeed())
	g.Expect(current.Status.TrustRoot).To(BeNil())
	g.Expect(current.Status.Keys).To(Equal(legacyKeys))
	g.Expect(meta.IsStatusConditionFalse(current.Status.Conditions, tufConstants.TrustRootSynced)).To(BeTrue())
}
