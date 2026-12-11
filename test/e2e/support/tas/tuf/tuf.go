package tuf

import (
	"context"
	"fmt"
	"slices"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/test/e2e/support/condition"
	"github.com/securesign/operator/test/e2e/support/tas/securesign"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func Verify(ctx context.Context, cli client.Client, namespace string, name string) {
	Eventually(func(g Gomega, ctx context.Context) {
		instance := &rhtasv1.Tuf{}
		g.Expect(cli.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, instance)).To(Succeed())
		g.Expect(condition.IsReady(instance)).To(BeTrue(), "TUF is not Ready")
		expectTrustRootSynced(g, instance)
	}).WithContext(ctx).Should(Succeed())

	Eventually(condition.DeploymentIsRunning).WithContext(ctx).
		WithArguments(cli, namespace, constants.ComponentName).
		Should(BeTrue())
}

func expectTrustRootSynced(g Gomega, instance *rhtasv1.Tuf) {
	synced := meta.FindStatusCondition(instance.Status.Conditions, constants.TrustRootSynced)
	g.Expect(synced).ToNot(BeNil(), "missing %s condition", constants.TrustRootSynced)
	g.Expect(synced.Status).To(Equal(metav1.ConditionTrue), "%s: %s", synced.Reason, synced.Message)
	g.Expect(synced.ObservedGeneration).To(Equal(instance.Generation), "%s observed generation", constants.TrustRootSynced)
}

func Get(ctx context.Context, cli client.Client, ns string, name string) *rhtasv1.Tuf {
	instance := &rhtasv1.Tuf{}
	if e := cli.Get(ctx, types.NamespacedName{
		Namespace: ns,
		Name:      name,
	}, instance); errors.IsNotFound(e) {
		return nil
	}
	return instance
}

func GetServerPod(ctx context.Context, cli client.Client, ns string) *v1.Pod {
	list := &v1.PodList{}
	_ = cli.List(ctx, list, client.InNamespace(ns), client.MatchingLabels{labels.LabelAppComponent: constants.ComponentName})
	for _, pod := range list.Items {
		if _, hasLabel := pod.Labels["batch.kubernetes.io/job-name"]; !hasLabel {
			return &pod
		}
	}
	return nil
}

// RotateTufRepository bumps the active binding and retains an expired copy of
// the published entry for each listed component. An empty list is a no-op.
func RotateTufRepository(ctx context.Context, cli client.Client, namespace string, name string, components ...trustroot.ComponentKey) {
	if len(components) == 0 {
		return
	}
	Expect(components).To(HaveEach(BeElementOf(trustroot.CTFE, trustroot.Rekor, trustroot.Fulcio, trustroot.TSA)))

	key := client.ObjectKey{Namespace: namespace, Name: name}
	var baseline *rhtasv1.Tuf
	Eventually(func(g Gomega, ctx context.Context) {
		current := &rhtasv1.Tuf{}
		g.Expect(cli.Get(ctx, key, current)).To(Succeed())
		expectTrustRootSynced(g, current)
		g.Expect(current.Status.TrustRoot).ToNot(BeNil())
		g.Expect(current.Status.TrustRoot.Published).ToNot(BeNil())
		baseline = current
	}).WithContext(ctx).Should(Succeed())

	now := metav1.Now()
	nextVersion := baseline.Status.TrustRoot.PublishedTargetsVersion + 1
	published := baseline.Status.TrustRoot.Published.DeepCopy()

	Eventually(func(g Gomega) error {
		s := securesign.Get(ctx, cli, namespace, name)
		g.Expect(s).ToNot(BeNil())

		spec := &s.Spec.Tuf
		if slices.Contains(components, trustroot.CTFE) {
			spec.Ctlog = rotateBindings(g, spec.Ctlog, published.Ctlog, rhtasv1.TufKeyCTFE, nextVersion, now)
		}
		if slices.Contains(components, trustroot.Rekor) {
			spec.Rekor = rotateBindings(g, spec.Rekor, published.Rekor, rhtasv1.TufKeyRekor, nextVersion, now)
		}
		if slices.Contains(components, trustroot.Fulcio) {
			spec.Fulcio = rotateFulcioBindings(g, spec.Fulcio, published.Fulcio, rhtasv1.TufKeyFulcio, nextVersion, now)
		}
		if slices.Contains(components, trustroot.TSA) {
			spec.Tsa = rotateBindings(g, spec.Tsa, published.Tsa, rhtasv1.TufKeyTSA, nextVersion, now)
		}
		return cli.Update(ctx, s)
	}).Should(Succeed())

	Eventually(func(g Gomega, ctx context.Context) {
		current := &rhtasv1.Tuf{}
		g.Expect(cli.Get(ctx, key, current)).To(Succeed())
		g.Expect(current.Generation).To(BeNumerically(">", baseline.Generation), "TUF generation after updating the bindings")
		expectTrustRootSynced(g, current)
		g.Expect(current.Status.TrustRoot).ToNot(BeNil())
		g.Expect(current.Status.TrustRoot.PublishedTargetsVersion).To(Equal(nextVersion))
	}).WithContext(ctx).Should(Succeed())
}

func rotateBindings(g Gomega, spec, published []rhtasv1.TrustRootBinding, base string, version int64, now metav1.Time) []rhtasv1.TrustRootBinding {
	si, pi := activeIndexes(g, spec, published)
	g.Expect(published[pi].Ref).To(BeNil())
	expired := published[pi].DeepCopy()
	if expired.ValidFor == nil {
		expired.ValidFor = &rhtasv1.ValidFor{}
	}
	expired.ValidFor.End = ptr.To(now)

	g.Expect(spec[si].Ref).ToNot(BeNil())
	spec[si].TargetName = fmt.Sprintf("%s-v%d", base, version)
	spec[si].ValidFor = &rhtasv1.ValidFor{Start: ptr.To(now)}
	return append(spec, *expired)
}

func rotateFulcioBindings(g Gomega, spec, published []rhtasv1.TrustRootBindingWithOIDC, base string, version int64, now metav1.Time) []rhtasv1.TrustRootBindingWithOIDC {
	si, pi := activeIndexes(g, trustroot.AsTrustRootBindings(spec), trustroot.AsTrustRootBindings(published))

	g.Expect(published[pi].Ref).To(BeNil())
	expired := published[pi].DeepCopy()
	if expired.ValidFor == nil {
		expired.ValidFor = &rhtasv1.ValidFor{}
	}
	expired.ValidFor.End = ptr.To(now)

	g.Expect(spec[si].Ref).ToNot(BeNil())
	spec[si].TargetName = fmt.Sprintf("%s-v%d", base, version)
	spec[si].ValidFor = &rhtasv1.ValidFor{Start: ptr.To(now)}
	return append(spec, *expired)
}

func activeIndexes(g Gomega, spec, published []rhtasv1.TrustRootBinding) (specIdx, pubIdx int) {
	g.Expect(spec).ToNot(BeEmpty())
	g.Expect(published).ToNot(BeEmpty())
	specIdx = activeIndex(spec)
	g.Expect(specIdx).To(BeNumerically(">=", 0), "no active Spec binding")
	pubIdx = matchPublished(published, spec[specIdx].TargetName)
	g.Expect(pubIdx).To(BeNumerically(">=", 0), "no published active binding")
	return
}

func isExpired(b rhtasv1.TrustRootBinding) bool {
	return b.ValidFor != nil && b.ValidFor.End != nil
}

func activeIndex(bindings []rhtasv1.TrustRootBinding) int {
	if i := slices.IndexFunc(bindings, func(b rhtasv1.TrustRootBinding) bool {
		return !isExpired(b) && b.Ref != nil
	}); i >= 0 {
		return i
	}
	return slices.IndexFunc(bindings, func(b rhtasv1.TrustRootBinding) bool { return !isExpired(b) })
}

func matchPublished(published []rhtasv1.TrustRootBinding, targetName string) int {
	if i := slices.IndexFunc(published, func(b rhtasv1.TrustRootBinding) bool {
		return !isExpired(b) && b.TargetName == targetName
	}); i >= 0 {
		return i
	}
	return slices.IndexFunc(published, func(b rhtasv1.TrustRootBinding) bool { return !isExpired(b) })
}

func SetTufReplicaCount(ctx context.Context, cli client.Client, namespace, securesignDeploymentName string, replicaCount int32) {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		s := securesign.Get(ctx, cli, namespace, securesignDeploymentName)
		Expect(s).ToNot(BeNil())

		s.Spec.Tuf.Replicas = &replicaCount
		return cli.Update(ctx, s)
	})
	Expect(err).ToNot(HaveOccurred())

	Eventually(func(g Gomega, ctx context.Context) {
		tf := securesign.Get(ctx, cli, namespace, securesignDeploymentName)
		g.Expect(tf).ToNot(BeNil())
		g.Expect(tf.Spec.Tuf.Replicas).To(Equal(ptr.To(replicaCount)))
	}).WithContext(ctx).Should(Succeed())
}
