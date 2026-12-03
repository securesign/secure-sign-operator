package trustrootsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const syncJobUID = types.UID("trust-root-sync-uid")
const syncTufUID = types.UID("tuf-uid")

func newTestSyncJobLimiter() workqueue.TypedRateLimiter[types.UID] {
	return workqueue.NewTypedItemExponentialFailureRateLimiter[types.UID](
		tufConstants.TrustRootSyncRetryBase, tufConstants.TrustRootSyncRetryMax,
	)
}

func setupProcessSyncResultsAction(limiter workqueue.TypedRateLimiter[types.UID], objs ...client.Object) *processSyncResultsAction {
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

	a := NewProcessSyncResultsAction(limiter)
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

func failedSyncJob(ns string) *batchv1.Job {
	return baseSyncJob(ns, func(job *batchv1.Job) {
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobFailed,
			Status: corev1.ConditionTrue,
		}}
	})
}

func completedSyncJob(ns string, desired rhtasv1.TrustRootSnapshot, operations ...jsonpatch.Operation) *batchv1.Job {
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
	action := NewProcessSyncResultsAction(newTestSyncJobLimiter())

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
			name: "invalid observed generation",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				job := completedSyncJob(ns, rhtasv1.TrustRootSnapshot{})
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
				job := completedSyncJob(ns, rhtasv1.TrustRootSnapshot{})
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
				job := completedSyncJob(ns, rhtasv1.TrustRootSnapshot{})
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
				return instance, []client.Object{instance, completedSyncJob(ns, rhtasv1.TrustRootSnapshot{}), succeededSyncPod(ns, 7)}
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
			name: "successful no-op sync updates the snapshot at the same targets version",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				instance := syncingTuf(ns)
				instance.Status.TrustRoot.PublishedTargetsVersion = 7
				instance.Status.TrustRoot.Published.Ctlog = []rhtasv1.TrustRootBinding{{TargetName: "legacy"}}
				remove := jsonpatch.NewOperation("remove", "/components/ctlog/legacy", nil)
				job := completedSyncJob(ns, rhtasv1.TrustRootSnapshot{}, remove)
				return instance, []client.Object{instance, job, succeededSyncPod(ns, 7)}
			},
			result: testAction.Return(),
			synced: &metav1.Condition{Status: metav1.ConditionTrue, Reason: tufConstants.Synchronized},
			verify: func(ctx context.Context, g Gomega, cli client.Client, ns string, instance *rhtasv1.Tuf) {
				found := &rhtasv1.Tuf{}
				g.Expect(cli.Get(ctx, client.ObjectKeyFromObject(instance), found)).To(Succeed())
				g.Expect(found.Status.TrustRoot.Published.Ctlog).To(BeEmpty())
				g.Expect(found.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(7)))
				err := cli.Get(ctx, client.ObjectKey{Namespace: ns, Name: syncJobName}, &batchv1.Job{})
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			},
		},
		{
			name: "successful sync publishes trust root",
			setup: func(ns string) (*rhtasv1.Tuf, []client.Object) {
				binding := fixedRekorBinding()
				desired := rhtasv1.TrustRootSnapshot{Rekor: []rhtasv1.TrustRootBinding{binding}}
				instance := syncingTuf(ns)
				addTarget := jsonpatch.NewOperation("add", "/components/rekor/"+binding.TargetName, trustroot.ResolvedBinding{
					BaseURL:       binding.URL,
					TrustMaterial: testPEM,
				})
				job := completedSyncJob(ns, desired, addTarget)
				pod := succeededSyncPod(ns, 6)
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
				g.Expect(found.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(6)))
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
			action := setupProcessSyncResultsAction(newTestSyncJobLimiter(), objs...)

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

func TestProcessSyncResults_SourceSecret(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		deleteSource bool
	}{
		{name: "reuses the existing immutable Secret"},
		{name: "snapshots published material when the source Secret was deleted", deleteSource: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, g := t.Context(), NewWithT(t)
			ns := "test"
			instance := syncingTuf(ns)
			instance.Generation++
			binding := fixedRekorBinding()
			patch := jsonpatch.NewOperation("add", "/components/rekor/"+binding.TargetName, trustroot.ResolvedBinding{
				BaseURL: binding.URL, TrustMaterial: testPEM,
			})
			job := completedSyncJob(ns, rhtasv1.TrustRootSnapshot{Rekor: []rhtasv1.TrustRootBinding{binding}}, patch)
			source := rekorSecret(ns)
			source.Immutable = ptr.To(true)
			process := setupProcessSyncResultsAction(newTestSyncJobLimiter(), instance, job, succeededSyncPod(ns, 6), source)
			if tt.deleteSource {
				g.Expect(process.Client.Delete(ctx, source)).To(Succeed())
			}

			g.Expect(process.Handle(ctx, instance)).To(Equal(testAction.Return()))
			var current rhtasv1.Tuf
			g.Expect(process.Client.Get(ctx, client.ObjectKeyFromObject(instance), &current)).To(Succeed())
			g.Expect(current.Status.TrustRoot).NotTo(BeNil())
			g.Expect(current.Status.TrustRoot.Published).NotTo(BeNil())
			g.Expect(current.Status.TrustRoot.Published.Rekor).To(HaveLen(1))
			ref := current.Status.TrustRoot.Published.Rekor[0].SecretRef
			g.Expect(ref).NotTo(BeNil())
			if tt.deleteSource {
				g.Expect(ref.Name).NotTo(Equal(source.Name))
			} else {
				g.Expect(ref).To(Equal(binding.SecretRef))
			}
			var published corev1.Secret
			g.Expect(process.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: ref.Name}, &published)).To(Succeed())
			g.Expect(published.Immutable).To(HaveValue(BeTrue()))
			g.Expect(published.Data[ref.Key]).To(Equal([]byte(testPEM)))
			var secrets corev1.SecretList
			g.Expect(process.Client.List(ctx, &secrets, client.InNamespace(ns))).To(Succeed())
			g.Expect(secrets.Items).To(HaveLen(1))
			g.Expect(current.Status.TrustRoot.PublishedTargetsVersion).To(Equal(int64(6)))
			cond := meta.FindStatusCondition(current.Status.Conditions, tufConstants.TrustRootSynced)
			g.Expect(cond).NotTo(BeNil())
			g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
			g.Expect(cond.ObservedGeneration).To(Equal(instance.Generation - 1))
			g.Expect(apierrors.IsNotFound(process.Client.Get(ctx, client.ObjectKeyFromObject(job), &batchv1.Job{}))).To(BeTrue())
		})
	}
}

type retryTestResult struct {
	process  *processSyncResultsAction
	instance *rhtasv1.Tuf
	start    time.Time
	result   *action.Result
}

func TestProcessSyncResults_RetryFailedJob(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		limiter  workqueue.TypedRateLimiter[types.UID]
		validate func(*testing.T, retryTestResult)
	}{
		"first retry": {
			limiter: newTestSyncJobLimiter(),
			validate: func(t *testing.T, retry retryTestResult) {
				expectScheduledRetry(t, retry, 30*time.Second, 1)
			},
		},
		"uses the configured limiter delay": {
			limiter: workqueue.NewTypedItemExponentialFailureRateLimiter[types.UID](7*time.Second, time.Minute),
			validate: func(t *testing.T, retry retryTestResult) {
				expectScheduledRetry(t, retry, 7*time.Second, 1)
			},
		},
		"fifth retry": {
			limiter: syncJobLimiterAfterRetries(4),
			validate: func(t *testing.T, retry retryTestResult) {
				ctx, g := t.Context(), NewWithT(t)
				job := expectScheduledRetry(t, retry, 8*time.Minute, 5)
				key := client.ObjectKeyFromObject(job)
				deadline := job.Annotations[tufConstants.RetryAtAnnotation]
				process := retry.process

				g.Expect(process.Handle(ctx, retry.instance).Err).To(Succeed())
				g.Expect(process.limiter.NumRequeues(retry.instance.UID)).To(Equal(5))
				g.Expect(process.Client.Get(ctx, key, job)).To(Succeed())
				g.Expect(job.Annotations[tufConstants.RetryAtAnnotation]).To(Equal(deadline))
			},
		},
		"exhausted budget": {
			limiter: syncJobLimiterAfterRetries(5),
			validate: func(t *testing.T, retry retryTestResult) {
				ctx, g := t.Context(), NewWithT(t)
				process := retry.process
				drift := testAction.PrepareAction(process.Client, NewDetectSyncDriftAction(process.limiter))
				g.Expect(retry.result).To(Equal(testAction.Return()))
				expectFailedSyncCondition(t, retry, tufConstants.SyncRetriesExhausted)
				g.Expect(drift.Handle(ctx, retry.instance)).To(Equal(testAction.Return()))
				var job batchv1.Job
				key := client.ObjectKey{Namespace: retry.instance.Namespace, Name: syncJobName}
				g.Expect(process.Client.Get(ctx, key, &job)).To(Succeed())
				g.Expect(job.Annotations).ToNot(HaveKey(tufConstants.RetryAtAnnotation))
				g.Expect(process.limiter.NumRequeues(retry.instance.UID)).To(Equal(5))
				expectFailedSyncCondition(t, retry, tufConstants.SyncRetriesExhausted)
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, g := t.Context(), NewWithT(t)
			instance := syncingTuf("tuf-test")
			process := setupProcessSyncResultsAction(tt.limiter, instance, failedSyncJob(instance.Namespace))

			start := time.Now()
			result := process.Handle(ctx, instance)
			g.Expect(result).ToNot(BeNil())
			g.Expect(result.Err).To(Succeed())
			tt.validate(t, retryTestResult{
				process:  process,
				instance: instance,
				start:    start,
				result:   result,
			})
		})
	}
}

func TestProcessSyncResults_SchedulesRetryWithUnchangedStatus(t *testing.T) {
	t.Parallel()
	instance := syncingTuf("tuf-test")
	stored := instance.DeepCopy()
	stored.SetCondition(metav1.Condition{
		Type:               tufConstants.TrustRootSynced,
		Status:             metav1.ConditionFalse,
		Reason:             state.Failure.String(),
		Message:            fmt.Sprintf("TUF trust root synchronization job failed: %d retries left", tufConstants.MaxTrustRootSyncRetries),
		ObservedGeneration: instance.Generation,
	})
	process := setupProcessSyncResultsAction(newTestSyncJobLimiter(), stored, failedSyncJob(instance.Namespace))
	start := time.Now()
	result := process.Handle(t.Context(), instance)
	expectScheduledRetry(t, retryTestResult{
		process: process, instance: instance, start: start, result: result,
	}, tufConstants.TrustRootSyncRetryBase, 1)
}

func syncJobLimiterAfterRetries(retries int) workqueue.TypedRateLimiter[types.UID] {
	limiter := newTestSyncJobLimiter()
	for range retries {
		limiter.When(syncTufUID)
	}
	return limiter
}

func expectScheduledRetry(t *testing.T, retry retryTestResult, delay time.Duration, count int) *batchv1.Job {
	t.Helper()
	g := NewWithT(t)
	var job batchv1.Job
	key := client.ObjectKey{Namespace: retry.instance.Namespace, Name: syncJobName}
	g.Expect(retry.process.Client.Get(t.Context(), key, &job)).To(Succeed())
	deadline, err := syncJobRetryDeadline(&job)
	g.Expect(err).To(Succeed())
	g.Expect(deadline).To(BeTemporally(">=", retry.start.Add(delay)))
	g.Expect(deadline).To(BeTemporally("<=", time.Now().Add(delay)))
	g.Expect(retry.result.Result.RequeueAfter).To(BeNumerically(">", 0))
	g.Expect(retry.process.limiter.NumRequeues(retry.instance.UID)).To(Equal(count))
	expectFailedSyncCondition(t, retry, state.Failure.String())
	return &job
}

func expectFailedSyncCondition(t *testing.T, retry retryTestResult, reason string) {
	t.Helper()
	g := NewWithT(t)
	var storedTuf rhtasv1.Tuf
	g.Expect(retry.process.Client.Get(t.Context(), client.ObjectKeyFromObject(retry.instance), &storedTuf)).To(Succeed())
	condition := meta.FindStatusCondition(storedTuf.Status.Conditions, tufConstants.TrustRootSynced)
	g.Expect(condition).ToNot(BeNil())
	g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
	g.Expect(condition.Reason).To(Equal(reason))
}

type rejectRetryDeadlinePatch struct {
	client.Client
}

func (rejectRetryDeadlinePatch) Patch(context.Context, client.Object, client.Patch, ...client.PatchOption) error {
	return errors.New("retry deadline patch rejected")
}

func TestProcessSyncResults_DeadlinePatchFailure(t *testing.T) {
	t.Parallel()
	ctx, g := t.Context(), NewWithT(t)
	instance := syncingTuf("tuf-test")
	failed := failedSyncJob(instance.Namespace)
	process := setupProcessSyncResultsAction(newTestSyncJobLimiter(), instance, failed)
	process.Client = rejectRetryDeadlinePatch{Client: process.Client}

	result := process.Handle(ctx, instance)
	g.Expect(result.Err).To(MatchError(ContainSubstring("retry deadline patch rejected")))
	g.Expect(process.limiter.NumRequeues(instance.UID)).To(Equal(1))

	var storedTuf rhtasv1.Tuf
	g.Expect(process.Client.Get(ctx, client.ObjectKeyFromObject(instance), &storedTuf)).To(Succeed())
	g.Expect(process.CanHandle(ctx, &storedTuf)).To(BeFalse())

	drift := testAction.PrepareAction(process.Client, NewDetectSyncDriftAction(process.limiter))
	g.Expect(drift.Handle(ctx, &storedTuf)).To(Equal(testAction.Requeue()))
	g.Expect(process.limiter.NumRequeues(instance.UID)).To(Equal(1))
	g.Expect(apierrors.IsNotFound(process.Client.Get(ctx, client.ObjectKeyFromObject(failed), &batchv1.Job{}))).To(BeTrue())
}
