package actions

import (
	"context"
	"slices"
	"testing"
	"time"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/utils/kubernetes"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestRefreshCronJobLifecycle(t *testing.T) {
	var blockDeletion bool
	a, tuf := refreshFixture(t, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := (&client.DeleteOptions{}).ApplyOptions(opts)
			if ptr.Deref(options.PropagationPolicy, "") != metav1.DeletePropagationForeground || options.Preconditions == nil {
				t.Fatal("refresh cleanup must use foreground deletion with an ownership precondition")
			}
			if blockDeletion {
				return nil
			}
			return c.Delete(ctx, obj, opts...)
		},
	})
	cleanup := NewRefreshCronJobsCleanupAction(a.reader)
	cleanup.InjectClient(a.Client)
	expectRoles := func(want ...string) {
		t.Helper()
		var jobs batchv1.CronJobList
		if err := a.Client.List(t.Context(), &jobs, client.InNamespace(tuf.Namespace)); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(jobs.Items))
		for _, job := range jobs.Items {
			got = append(got, job.Labels[refreshRoleLabel])
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("CronJobs for roles %v, want %v", got, want)
		}
	}
	reconcile := func() {
		t.Helper()
		if result := cleanup.Handle(t.Context(), tuf); result != nil {
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			return
		}
		if a.CanHandle(t.Context(), tuf) {
			if result := a.Handle(t.Context(), tuf); result != nil && result.Err != nil {
				t.Fatal(result.Err)
			}
		}
	}

	tuf.Annotations = nil
	reconcile()
	expectRoles()
	tuf.Annotations = map[string]string{constants.RepositoryVersionAnnotation: constants.TufVersionV1}
	tuf.Status.Conditions[0].Status = metav1.ConditionFalse
	reconcile()
	expectRoles()
	tuf.Status.Conditions[0].Status = metav1.ConditionTrue
	reconcile()
	expectRoles("root", "snapshot", "targets", "timestamp")

	tuf.Spec.Metadata.Timestamp.RefreshInterval.Duration = 16 * time.Hour
	reconcile()
	timestamp := &batchv1.CronJob{}
	if err := a.Client.Get(t.Context(), client.ObjectKey{Namespace: tuf.Namespace, Name: refreshResourceName(tuf.Name, "timestamp")}, timestamp); err != nil {
		t.Fatal(err)
	}
	args := timestamp.Spec.JobTemplate.Spec.Template.Spec.Containers[0].Args
	if !slices.Contains(args, "16h0m0s") {
		t.Fatalf("updated refresh interval missing from %v", args)
	}
	timestamp.Spec.Schedule = "*/15 * * * *"
	timestamp.Spec.Suspend = ptr.To(true)
	if err := a.Client.Update(t.Context(), timestamp, client.FieldOwner("test-admin")); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if err := a.Client.Get(t.Context(), client.ObjectKeyFromObject(timestamp), timestamp); err != nil {
		t.Fatal(err)
	}
	if timestamp.Spec.Schedule != "0 * * * *" || !ptr.Deref(timestamp.Spec.Suspend, false) {
		t.Fatal("reconcile must restore the schedule and preserve the administrator's suspension")
	}

	tuf.Spec.Metadata.Root.Signer = nil
	reconcile()
	expectRoles("snapshot", "targets", "timestamp")

	tuf.Spec.Metadata.Snapshot.Signer = nil
	reconcile()
	expectRoles("timestamp")

	blockDeletion = true
	tuf.Annotations = nil
	if result := cleanup.Handle(t.Context(), tuf); result == nil || result.Err != nil || result.Result.RequeueAfter == 0 {
		t.Fatalf("migration must wait for active refresh cleanup, got %+v", result)
	}
	expectRoles("timestamp")
	blockDeletion = false
	reconcile()
	expectRoles()

	tuf.Annotations = map[string]string{constants.RepositoryVersionAnnotation: constants.TufVersionV1}
	reconcile()
	expectRoles("timestamp")
	tuf.Spec.Metadata.RoleAutoRefresh = false
	reconcile()
	expectRoles()
	runner := &corev1.ServiceAccount{}
	if err := a.Client.Get(t.Context(), client.ObjectKey{Namespace: tuf.Namespace, Name: refreshResourceName(tuf.Name, "runner")}, runner); err != nil {
		t.Fatal(err)
	}
	if !metav1.IsControlledBy(runner, tuf) || ptr.Deref(runner.AutomountServiceAccountToken, true) {
		t.Fatal("the retained refresh runner must be owned by Tuf and have token automount disabled")
	}
}

func TestRefreshCronJobWorkload(t *testing.T) {
	a, tuf := refreshFixture(t, interceptor.Funcs{})
	tuf.Spec.Metadata.Snapshot.Signer = &rhtasv1.TufSigner{
		Kms: &rhtasv1.KMS{KeyResource: "hashivault://snapshot-key"},
	}
	tuf.Spec.Auth = &rhtasv1.Auth{Env: []corev1.EnvVar{{
		Name: "VAULT_ADDR", Value: "https://vault.example.test",
	}}}
	if result := a.Handle(t.Context(), tuf); result != nil {
		t.Fatalf("create refresh CronJobs: %+v", result)
	}

	for _, spec := range refreshRoles {
		t.Run(string(spec.role), func(t *testing.T) {
			job := &batchv1.CronJob{}
			if err := a.Client.Get(t.Context(), client.ObjectKey{Namespace: tuf.Namespace, Name: refreshResourceName(tuf.Name, string(spec.role))}, job); err != nil {
				t.Fatal(err)
			}
			schedule := "0 0 * * *"
			if spec.role == refreshTimestamp {
				schedule = "0 * * * *"
			}
			if !metav1.IsControlledBy(job, tuf) || job.Spec.Schedule != schedule || job.Spec.ConcurrencyPolicy != batchv1.ForbidConcurrent ||
				job.Spec.StartingDeadlineSeconds == nil || job.Spec.SuccessfulJobsHistoryLimit == nil || job.Spec.FailedJobsHistoryLimit == nil {
				t.Fatalf("unexpected owner or scheduling configuration for %s", job.Name)
			}
			pod := job.Spec.JobTemplate.Spec.Template.Spec
			container := pod.Containers[0]
			if container.Image != images.Registry.Get(images.Tuf) || !slices.Equal(container.Command, []string{"/usr/bin/tufcli"}) {
				t.Fatalf("unexpected refresh container: %v %v", container.Image, container.Command)
			}
			if ptr.Deref(pod.AutomountServiceAccountToken, true) || pod.ServiceAccountName != refreshResourceName(tuf.Name, "runner") ||
				pod.Affinity.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0].TopologyKey != "kubernetes.io/hostname" ||
				pod.SecurityContext == nil || container.SecurityContext == nil {
				t.Fatalf("unexpected placement or security configuration for %s", job.Name)
			}
			if !slices.Equal(container.Args[:3], []string{"refresh", "--role", string(spec.role)}) ||
				!slices.Contains(container.Args, "--allow-expired-repo") {
				t.Fatalf("unexpected refresh command: %v", container.Args)
			}
			var keys []string
			for _, volume := range pod.Volumes {
				if volume.Name == refreshKeysVolume {
					for _, source := range volume.Projected.Sources {
						for _, key := range source.Secret.Items {
							keys = append(keys, key.Path)
						}
					}
				}
			}
			var want []string
			for _, role := range spec.chain {
				if role != refreshSnapshot {
					want = append(want, string(role)+".pem")
				}
			}
			if !slices.Equal(keys, want) {
				t.Fatalf("mounted signing keys = %v, want %v", keys, want)
			}
			wantsVault := slices.Contains(spec.chain, refreshSnapshot)
			if slices.Contains(container.Args, "hashivault://snapshot-key") != wantsVault ||
				slices.ContainsFunc(container.Env, func(env corev1.EnvVar) bool { return env.Name == "VAULT_ADDR" }) != wantsVault {
				t.Fatalf("Vault signer and credentials must only be available to its signing chain")
			}
		})
	}
}

func refreshFixture(t *testing.T, hooks interceptor.Funcs) (*refreshCronJobs, *rhtasv1.Tuf) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{rhtasv1.AddToScheme, batchv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(hooks).Build()
	a := &refreshCronJobs{reader: c}
	a.InjectClient(kubernetes.WithFieldManager(c, "test-refresh"))
	role := func(name string) *rhtasv1.TufRoleConfig {
		return &rhtasv1.TufRoleConfig{
			ExpirationPolicy: &metav1.Duration{Duration: 24 * time.Hour},
			RefreshInterval:  &metav1.Duration{Duration: 12 * time.Hour},
			Signer: &rhtasv1.TufSigner{KeyRef: &rhtasv1.SecretKeySelector{
				LocalObjectReference: rhtasv1.LocalObjectReference{Name: "repository-keys"},
				Key:                  name + ".pem",
			}},
		}
	}
	return a, &rhtasv1.Tuf{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test", Namespace: "testing", UID: "test-tuf-uid",
			Annotations: map[string]string{constants.RepositoryVersionAnnotation: constants.TufVersionV1},
		},
		Spec: rhtasv1.TufSpec{Metadata: &rhtasv1.TufMetadataConfig{
			RoleAutoRefresh: true,
			Root:            role("root"), Targets: role("targets"), Snapshot: role("snapshot"), Timestamp: role("timestamp"),
		}},
		Status: rhtasv1.TufStatus{
			PvcName:    "repository-pvc",
			Conditions: []metav1.Condition{{Type: constants.RepositoryCondition, Status: metav1.ConditionTrue}},
		},
	}
}
