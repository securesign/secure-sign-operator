package trustrootsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/state"
	testAction "github.com/securesign/operator/internal/testing/action"
	k8s "github.com/securesign/operator/internal/utils/kubernetes"
	"gomodules.xyz/jsonpatch/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testPEM = `-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEZFt6NEqMxaeU76lnlYzFUNjFQGHq
NF46BPCTlP/FgfMZjN608cDXf3LM5hTbvNyCEabE+4MbOcEMXhDQUlYFvA==
-----END PUBLIC KEY-----
`

func setupDetectSyncDriftAction(objs ...client.Object) *detectSyncDriftAction {
	scheme := runtime.NewScheme()
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(batchv1.AddToScheme(scheme))
	utilruntime.Must(rhtasv1.AddToScheme(scheme))

	builder := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&rhtasv1.Tuf{}, &batchv1.Job{})
	if len(objs) > 0 {
		builder = builder.WithObjects(objs...)
	}
	cli := k8s.WithFieldManager(builder.Build(), "tuf-controller")

	a := NewDetectSyncDriftAction(newTestSyncJobLimiter())
	return testAction.PrepareAction(cli, a).(*detectSyncDriftAction)
}

func readyTuf(ns string, mutate func(*rhtasv1.Tuf)) *rhtasv1.Tuf {
	instance := &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tuf",
			Namespace: ns,
			Annotations: map[string]string{
				tufConstants.RepositoryVersionAnnotation: tufConstants.TufVersionV1,
			},
			Generation: 3,
		},
		Spec: rhtasv1.TufSpec{
			RootKeySecretRef: &rhtasv1.LocalObjectReference{Name: "tuf-root-keys"},
		},
		Status: rhtasv1.TufStatus{
			PvcName: "tuf-pvc",
			Conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 3},
			},
			TrustRoot: &rhtasv1.TrustRootStatus{
				Published: &rhtasv1.TrustRootSnapshot{},
			},
		},
	}
	if mutate != nil {
		mutate(instance)
	}
	return instance
}

func fixedRekorBinding() rhtasv1.TrustRootBinding {
	return rhtasv1.TrustRootBinding{
		ServiceReference: rhtasv1.ServiceReference{URL: "https://rekor.example.com"},
		SecretRef: &rhtasv1.SecretKeySelector{
			LocalObjectReference: rhtasv1.LocalObjectReference{Name: "keys"},
			Key:                  "rekor.pub",
		},
		TargetName: rhtasv1.TufKeyRekor,
	}
}

func rekorSecret(ns string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "keys", Namespace: ns},
		Data:       map[string][]byte{"rekor.pub": []byte(testPEM)},
	}
}

func TestDetectSyncDrift_CanHandle(t *testing.T) {
	t.Parallel()
	action := NewDetectSyncDriftAction(newTestSyncJobLimiter())

	tests := []struct {
		name              string
		tufGeneration     int64
		wantCanHandle     bool
		repositoryVersion string
		conditions        []metav1.Condition
	}{
		{
			name:              "handles a new generation after synchronization",
			tufGeneration:     3,
			wantCanHandle:     true,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 2},
			},
		},
		{
			name:              "skips a synchronized current generation",
			tufGeneration:     3,
			wantCanHandle:     false,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 3},
			},
		},
		{
			name:              "skips while sync in progress",
			tufGeneration:     3,
			wantCanHandle:     false,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress},
			},
		},
		{
			name:              "skips when not ready",
			tufGeneration:     3,
			wantCanHandle:     false,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionFalse, Reason: state.Creating.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized},
			},
		},
		{
			name:              "skips without trustroot-synced condition",
			tufGeneration:     3,
			wantCanHandle:     false,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
			},
		},
		{
			name:              "skips non-v1 repository",
			tufGeneration:     3,
			wantCanHandle:     false,
			repositoryVersion: "",
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized},
			},
		},
		{
			name:              "handles a pending current generation",
			tufGeneration:     3,
			wantCanHandle:     true,
			repositoryVersion: tufConstants.TufVersionV1,
			conditions: []metav1.Condition{
				{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionUnknown, Reason: state.Pending.String(), ObservedGeneration: 3},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			instance := &rhtasv1.Tuf{
				ObjectMeta: metav1.ObjectMeta{
					Name:       "tuf",
					Generation: tt.tufGeneration,
					Annotations: map[string]string{
						tufConstants.RepositoryVersionAnnotation: tt.repositoryVersion,
					},
				},
				Status: rhtasv1.TufStatus{Conditions: tt.conditions},
			}
			g.Expect(action.CanHandle(t.Context(), instance)).To(Equal(tt.wantCanHandle))
		})
	}
}

func TestDetectSyncDrift_Handle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		setup       func(ns string) (*rhtasv1.Tuf, []client.Object)
		result      *action.Result
		synced      *metav1.Condition
		expectJob   bool
		retainedJob bool
	}{
		{
			name: "no drift continues",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				binding := fixedRekorBinding()
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.Spec.Rekor = []rhtasv1.TrustRootBinding{binding}
					tuf.Status.TrustRoot.Published = &rhtasv1.TrustRootSnapshot{Rekor: []rhtasv1.TrustRootBinding{binding}}
				})
				return instance, []client.Object{instance, rekorSecret(ns)}
			},
			result: testAction.Continue(),
		},
		{
			name: "unchanged bindings synchronize the current generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, nil)
				instance.Generation++
				return instance, []client.Object{instance}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 4},
		},
		{
			name: "empty bootstrap repository is synchronized when no bindings are configured",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					meta.SetStatusCondition(&tuf.Status.Conditions, metav1.Condition{
						Type:   tufConstants.TrustRootSynced,
						Status: metav1.ConditionUnknown,
						Reason: state.Pending.String(),
					})
				})
				return instance, []client.Object{instance}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 3},
		},
		{
			name: "desired resolve pending",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.Spec.Rekor = []rhtasv1.TrustRootBinding{{
						ServiceReference: rhtasv1.ServiceReference{
							Ref: &rhtasv1.ServiceReferenceRef{Name: "missing-rekor", Namespace: ns},
						},
						TargetName: rhtasv1.TufKeyRekor,
					}}
				})
				return instance, []client.Object{instance}
			},
			result: testAction.Error(errors.New("resolve failed")),
			synced: &metav1.Condition{Status: metav1.ConditionUnknown, Reason: state.Pending.String()},
		},
		{
			name: "actual resolve failure",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.Spec.Rekor = []rhtasv1.TrustRootBinding{fixedRekorBinding()}
					tuf.Status.TrustRoot.Published = &rhtasv1.TrustRootSnapshot{
						Rekor: []rhtasv1.TrustRootBinding{{
							ServiceReference: rhtasv1.ServiceReference{URL: "https://rekor.example.com"},
							SecretRef: &rhtasv1.SecretKeySelector{
								LocalObjectReference: rhtasv1.LocalObjectReference{Name: "missing-keys"},
								Key:                  "rekor.pub",
							},
							TargetName: rhtasv1.TufKeyRekor,
						}},
					}
				})
				return instance, []client.Object{instance, rekorSecret(ns)}
			},
			result: testAction.Error(errors.New("resolve failed")),
			synced: &metav1.Condition{Status: metav1.ConditionFalse, Reason: state.Failure.String()},
		},
		{
			name: "rejects an existing job missing its generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) { tuf.UID = syncTufUID })
				job := baseSyncJob(ns, func(job *batchv1.Job) { delete(job.Annotations, tufObservedGenerationAnnotation) })
				return instance, []client.Object{instance, job}
			},
			result:      testAction.Error(errors.New("missing generation annotation")),
			expectJob:   true,
			retainedJob: true,
		},
		{
			name: "recovers a running job from an older generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.UID = syncTufUID
					tuf.Generation++
					tuf.Spec.Rekor = []rhtasv1.TrustRootBinding{fixedRekorBinding()}
				})
				return instance, []client.Object{instance, baseSyncJob(ns, nil), rekorSecret(ns)}
			},
			result:      testAction.Return(),
			synced:      &metav1.Condition{Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress, ObservedGeneration: 3},
			expectJob:   true,
			retainedJob: true,
		},
		{
			name: "recovers an unpublished completed job from an older generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.UID = syncTufUID
					tuf.Generation++
				})
				return instance, []client.Object{instance, completedSyncJob(ns, rhtasv1.TrustRootSnapshot{})}
			},
			result:      testAction.Return(),
			synced:      &metav1.Condition{Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress, ObservedGeneration: 3},
			expectJob:   true,
			retainedJob: true,
		},
		{
			name: "cleans up a completed job with an older targets version",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.UID = syncTufUID
					tuf.Status.TrustRoot.PublishedTargetsVersion = 8
				})
				return instance, []client.Object{instance, completedSyncJob(ns, rhtasv1.TrustRootSnapshot{}), succeededSyncPod(ns, 7)}
			},
			result: testAction.Requeue(),
			synced: &metav1.Condition{Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized, ObservedGeneration: 3},
		},
		{
			name: "recovers a completed job with the same targets version",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.UID = syncTufUID
					tuf.Status.TrustRoot.PublishedTargetsVersion = 7
				})
				return instance, []client.Object{instance, completedSyncJob(ns, rhtasv1.TrustRootSnapshot{}), succeededSyncPod(ns, 7)}
			},
			result:      testAction.Return(),
			synced:      &metav1.Condition{Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress, ObservedGeneration: 3},
			expectJob:   true,
			retainedJob: true,
		},
		{
			name: "cleans up an unannotated failed job immediately",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				instance.SetCondition(metav1.Condition{
					Type:   tufConstants.TrustRootSynced,
					Status: metav1.ConditionFalse,
					Reason: state.Failure.String(),
				})
				return instance, []client.Object{instance, failedSyncJob(ns)}
			},
			result: testAction.Requeue(),
		},
		{
			name: "drift starts sync job",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := readyTuf(ns, func(tuf *rhtasv1.Tuf) {
					tuf.Spec.Rekor = []rhtasv1.TrustRootBinding{fixedRekorBinding()}
					tuf.Status.TrustRoot.Published = &rhtasv1.TrustRootSnapshot{}
				})
				return instance, []client.Object{instance, rekorSecret(ns)}
			},
			result:    testAction.Return(),
			synced:    &metav1.Condition{Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress, ObservedGeneration: 3},
			expectJob: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			ns := t.Name()

			instance, objs := tt.setup(ns)
			action := setupDetectSyncDriftAction(objs...)

			result := action.Handle(t.Context(), instance)
			if tt.result != nil && tt.result.Err != nil {
				g.Expect(result).ToNot(BeNil())
				g.Expect(result.Err).To(HaveOccurred())
			} else {
				g.Expect(result).To(Equal(tt.result))
			}

			if tt.synced != nil {
				found := &rhtasv1.Tuf{}
				g.Expect(action.Client.Get(t.Context(), client.ObjectKeyFromObject(instance), found)).To(Succeed())
				cond := meta.FindStatusCondition(found.Status.Conditions, tufConstants.TrustRootSynced)
				g.Expect(cond).ToNot(BeNil())
				g.Expect(cond.Status).To(Equal(tt.synced.Status))
				g.Expect(cond.Reason).To(Equal(tt.synced.Reason))
				g.Expect(cond.ObservedGeneration).To(Equal(tt.synced.ObservedGeneration))
			}

			jobs := &batchv1.JobList{}
			g.Expect(action.Client.List(t.Context(), jobs, client.InNamespace(ns))).To(Succeed())
			if !tt.expectJob {
				g.Expect(jobs.Items).To(BeEmpty())
				return
			}

			g.Expect(jobs.Items).To(HaveLen(1))
			job := jobs.Items[0]
			g.Expect(job.Name).To(Equal(syncJobName))
			if tt.retainedJob {
				g.Expect(job.UID).To(Equal(syncJobUID))
				return
			}
			g.Expect(job.Spec.ActiveDeadlineSeconds).To(HaveValue(Equal(int64(120))))
			g.Expect(job.Annotations[tufObservedGenerationAnnotation]).To(Equal("3"))
			g.Expect(job.Annotations[trustRootDesiredAnnotation]).ToNot(BeEmpty())
			g.Expect(job.Annotations[trustRootPatchAnnotation]).ToNot(BeEmpty())

			g.Expect(job.Spec.Template.Spec.Containers).To(HaveLen(1))
			container := job.Spec.Template.Spec.Containers[0]
			g.Expect(container.Command).To(Equal([]string{"tufcli", "rhtas", "apply"}))
			securityContext := container.SecurityContext
			g.Expect(securityContext).ToNot(BeNil())
			g.Expect(securityContext.AllowPrivilegeEscalation).To(HaveValue(BeFalse()))
			g.Expect(securityContext.Capabilities).ToNot(BeNil())
			g.Expect(securityContext.Capabilities.Drop).To(ContainElement(corev1.Capability("ALL")))

			var desired rhtasv1.TrustRootSnapshot
			g.Expect(json.Unmarshal([]byte(job.Annotations[trustRootDesiredAnnotation]), &desired)).To(Succeed())
			g.Expect(desired.Rekor).To(HaveLen(1))
			g.Expect(desired.Rekor[0].TargetName).To(Equal(rhtasv1.TufKeyRekor))

			var patch []jsonpatch.Operation
			g.Expect(json.Unmarshal([]byte(job.Annotations[trustRootPatchAnnotation]), &patch)).To(Succeed())
			g.Expect(patch[0]).To(Equal(jsonpatch.NewOperation("test", "/apiVersion", "rhtas.tufcli/v1")))
		})
	}
}

func TestDetectSyncDrift_RejectsOversizedAnnotations(t *testing.T) {
	t.Parallel()
	ctx, g := t.Context(), NewWithT(t)
	const namespace = "tuf-test"
	instance := readyTuf(namespace, nil)
	// The patch and spec snapshot each fit on their own. Together they exceed the limit.
	instance.Spec.Rekor = make([]rhtasv1.TrustRootBinding, 64)
	for i := range instance.Spec.Rekor {
		binding := fixedRekorBinding()
		binding.TargetName = fmt.Sprintf("rekor-%02d.pub", i)
		binding.URL += "/" + strings.Repeat("a", 1900)
		instance.Spec.Rekor[i] = binding
	}
	detect := setupDetectSyncDriftAction(instance, rekorSecret(namespace))

	result := detect.Handle(ctx, instance)
	g.Expect(result).NotTo(BeNil())
	g.Expect(result.Err).To(MatchError(ContainSubstring("apply the trust root changes in smaller batches")))

	var current rhtasv1.Tuf
	g.Expect(detect.Client.Get(ctx, client.ObjectKeyFromObject(instance), &current)).To(Succeed())
	synced := meta.FindStatusCondition(current.Status.Conditions, tufConstants.TrustRootSynced)
	g.Expect(synced).NotTo(BeNil())
	g.Expect(synced.Status).To(Equal(metav1.ConditionFalse))
	g.Expect(synced.Message).To(Equal(result.Err.Error()))
	var jobs batchv1.JobList
	g.Expect(detect.Client.List(ctx, &jobs, client.InNamespace(namespace))).To(Succeed())
	g.Expect(jobs.Items).To(BeEmpty())
}
