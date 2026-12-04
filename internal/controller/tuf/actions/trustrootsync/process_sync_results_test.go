package trustrootsync

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/state"
	testAction "github.com/securesign/operator/internal/testing/action"
	k8s "github.com/securesign/operator/internal/utils/kubernetes"
	"gomodules.xyz/jsonpatch/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const syncJobUID = types.UID("trust-root-sync-uid")
const syncTufUID = types.UID("tuf-uid")

func setupProcessSyncResultsAction(objs ...client.Object) *processSyncResultsAction {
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

	a := NewProcessSyncResultsAction()
	return testAction.PrepareAction(cli, a).(*processSyncResultsAction)
}

func syncingTuf(ns string) *rhtasv1.Tuf {
	return readyTuf(ns, func(tuf *rhtasv1.Tuf) {
		tuf.UID = syncTufUID
		tuf.Status.Conditions = []metav1.Condition{
			{Type: constants.ReadyCondition, Status: metav1.ConditionTrue, Reason: state.Ready.String()},
			{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress, ObservedGeneration: tuf.Generation},
		}
	})
}

func baseSyncJob(ns string, mutate func(*batchv1.Job)) *batchv1.Job {
	owner := &rhtasv1.Tuf{ObjectMeta: metav1.ObjectMeta{Name: "tuf", UID: syncTufUID}}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:            syncJobName,
			Namespace:       ns,
			UID:             syncJobUID,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(owner, rhtasv1.GroupVersion.WithKind("Tuf"))},
			Annotations: map[string]string{
				tufObservedGenerationAnnotation: "3",
			},
		},
	}
	if mutate != nil {
		mutate(job)
	}
	return job
}

func completedSyncJob(ns string, desired rhtasv1.Components, operations ...jsonpatch.Operation) *batchv1.Job {
	raw, err := json.Marshal(desired)
	if err != nil {
		panic(err)
	}
	versionTest := jsonpatch.NewOperation("test", "/apiVersion", tufConstants.TufCliApiVersion)
	patch, err := json.Marshal(append([]jsonpatch.Operation{versionTest}, operations...))
	if err != nil {
		panic(err)
	}
	now := metav1.Now()
	return baseSyncJob(ns, func(job *batchv1.Job) {
		job.Annotations[trustRootDesiredAnnotation] = string(raw)
		job.Annotations[trustRootPatchAnnotation] = string(patch)
		job.Status.CompletionTime = &now
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		}}
	})
}

func succeededSyncPod(ns string, version int) *corev1.Pod {
	msg, err := json.Marshal(map[string]any{
		"targets": map[string]any{"version": version},
	})
	if err != nil {
		panic(err)
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "trust-root-sync-pod",
			Namespace: ns,
			Labels: map[string]string{
				batchv1.ControllerUidLabel: string(syncJobUID),
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: syncJobName,
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Message: string(msg)},
				},
			}},
		},
	}
}

func TestProcessSyncResults_CanHandle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	action := NewProcessSyncResultsAction()

	tests := []struct {
		name       string
		conditions []metav1.Condition
		expected   bool
	}{
		{
			name: "sync in progress",
			conditions: []metav1.Condition{
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionFalse, Reason: tufConstants.SyncInProgress},
			},
			expected: true,
		},
		{
			name: "synchronized",
			conditions: []metav1.Condition{
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized},
			},
			expected: false,
		},
		{
			name: "pending",
			conditions: []metav1.Condition{
				{Type: tufConstants.TrustRootSynced, Status: metav1.ConditionUnknown, Reason: state.Pending.String()},
			},
			expected: false,
		},
		{
			name:       "missing trustroot-synced",
			conditions: nil,
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			instance := &rhtasv1.Tuf{Status: rhtasv1.TufStatus{Conditions: tt.conditions}}
			g.Expect(action.CanHandle(ctx, instance)).To(Equal(tt.expected))
		})
	}
}

func TestProcessSyncResults_Handle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		setup  func(ns string) (*rhtasv1.Tuf, []client.Object)
		result *action.Result
		synced *metav1.Condition
		verify func(ctx context.Context, g Gomega, cli client.Client, ns string, instance *rhtasv1.Tuf)
	}{
		{
			name: "job missing",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				return instance, []client.Object{instance}
			},
			result: testAction.Error(errors.New("not found")),
		},
		{
			name: "job owned by another Tuf is rejected",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := baseSyncJob(ns, func(job *batchv1.Job) {
					job.OwnerReferences[0].UID = "another-tuf-uid"
				})
				return instance, []client.Object{instance, job}
			},
			result: testAction.Error(errors.New("job is not controlled by Tuf")),
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, _ *rhtasv1.Tuf) {
				g.Expect(cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})).To(Succeed())
			},
		},
		{
			name: "job still running requeues",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := baseSyncJob(ns, nil)
				return instance, []client.Object{instance, job}
			},
			result: testAction.RequeueAfter(5 * time.Second),
		},
		{
			name: "job failed",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := baseSyncJob(ns, func(job *batchv1.Job) {
					job.Status.Conditions = []batchv1.JobCondition{{
						Type:   batchv1.JobFailed,
						Status: corev1.ConditionTrue,
					}}
				})
				return instance, []client.Object{instance, job}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionFalse, Reason: state.Failure.String()},
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, _ *rhtasv1.Tuf) {
				g.Expect(cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})).To(Succeed())
			},
		},
		{
			name: "invalid observed generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := completedSyncJob(ns, rhtasv1.Components{})
				job.Annotations[tufObservedGenerationAnnotation] = "not-an-int"
				return instance, []client.Object{instance, job}
			},
			result: testAction.Error(errors.New("failed to parse sync job observed generation")),
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, _ *rhtasv1.Tuf) {
				g.Expect(cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})).To(Succeed())
			},
		},
		{
			name: "missing desired annotation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := completedSyncJob(ns, rhtasv1.Components{})
				delete(job.Annotations, trustRootDesiredAnnotation)
				return instance, []client.Object{instance, job}
			},
			result: testAction.Error(errors.New("trust root desired annotation not found")),
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, _ *rhtasv1.Tuf) {
				err := cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			},
		},
		{
			name: "invalid desired annotation json",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := completedSyncJob(ns, rhtasv1.Components{})
				job.Annotations[trustRootDesiredAnnotation] = "{"
				return instance, []client.Object{instance, job}
			},
			result: testAction.Error(errors.New("failed to unmarshal")),
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, _ *rhtasv1.Tuf) {
				err := cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			},
		},
		{
			name: "older targets version leaves the recorded publication intact",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				instance.Status.TrustRoot.PublishedTargetsVersion = 8
				return instance, []client.Object{instance, completedSyncJob(ns, rhtasv1.Components{}), succeededSyncPod(ns, 7)}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionUnknown, Reason: state.Pending.String()},
			verify: func(ctx context.Context, g Gomega, cli client.Client, _ string, instance *rhtasv1.Tuf) {
				found := &rhtasv1.Tuf{}
				g.Expect(cli.Get(ctx, client.ObjectKeyFromObject(instance), found)).To(Succeed())
				g.Expect(found.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(8)))
			},
		},
		{
			name: "successful sync publishes trust root",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				binding := fixedRekorBinding()
				desired := rhtasv1.Components{Rekor: []rhtasv1.TrustRootBinding{binding}}
				instance := syncingTuf(ns)
				addTarget := jsonpatch.NewOperation("add", "/components/rekor/"+binding.TargetName, trustroot.ResolvedBinding{
					BaseURL:       binding.URL,
					TrustMaterial: testPEM,
				})
				job := completedSyncJob(ns, desired, addTarget)
				pod := succeededSyncPod(ns, 7)
				return instance, []client.Object{instance, job, pod, rekorSecret(ns)}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized},
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, instance *rhtasv1.Tuf) {
				found := &rhtasv1.Tuf{}
				g.Expect(cli.Get(ctx, client.ObjectKeyFromObject(instance), found)).To(Succeed())
				g.Expect(found.Status.TrustRoot).ToNot(BeNil())
				g.Expect(found.Status.TrustRoot.Published).ToNot(BeNil())
				g.Expect(found.Status.TrustRoot.Published.Rekor).To(HaveLen(1))
				g.Expect(found.Status.TrustRoot.Published.Rekor[0].TargetName).To(Equal(rhtasv1.TufKeyRekor))
				g.Expect(found.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(7)))
				g.Expect(found.Status.TrustRoot.LastPublishTime).ToNot(BeNil())

				cond := meta.FindStatusCondition(found.Status.Conditions, tufConstants.TrustRootSynced)
				g.Expect(cond).ToNot(BeNil())
				g.Expect(cond.ObservedGeneration).To(Equal(int64(3)))
				g.Expect(cond.Message).To(ContainSubstring(syncJobName))

				err := cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			ns := t.Name()
			ctx := t.Context()

			instance, objs := tt.setup(ns)
			action := setupProcessSyncResultsAction(objs...)

			result := action.Handle(ctx, instance)
			if tt.result != nil && tt.result.Err != nil {
				g.Expect(result).ToNot(BeNil())
				g.Expect(result.Err).To(HaveOccurred())
			} else {
				g.Expect(result).To(Equal(tt.result))
			}

			if tt.synced != nil {
				found := &rhtasv1.Tuf{}
				g.Expect(action.Client.Get(ctx, client.ObjectKeyFromObject(instance), found)).To(Succeed())
				cond := meta.FindStatusCondition(found.Status.Conditions, tufConstants.TrustRootSynced)
				g.Expect(cond).ToNot(BeNil())
				g.Expect(cond.Status).To(Equal(tt.synced.Status))
				g.Expect(cond.Reason).To(Equal(tt.synced.Reason))
			}

			if tt.verify != nil {
				tt.verify(ctx, g, action.Client, ns, instance)
			}
		})
	}
}
