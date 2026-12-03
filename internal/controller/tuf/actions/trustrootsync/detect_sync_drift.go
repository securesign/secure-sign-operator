package trustrootsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/controller/traits"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/images"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	"github.com/securesign/operator/internal/utils/kubernetes/job"
	"gomodules.xyz/jsonpatch/v2"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	batchv1ac "k8s.io/client-go/applyconfigurations/batch/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	syncJobName                     = "trust-root-sync"
	trustRootDesiredAnnotation      = "rhtas.redhat.com/trust-root"
	tufObservedGenerationAnnotation = "rhtas.redhat.com/tuf-observed-generation"
	trustRootPatchAnnotation        = "rhtas.redhat.com/trust-root-patch"
	repositoryMountPath             = "/var/run/repository"
)

func NewDetectSyncDriftAction() action.Action[*rhtasv1.Tuf] {
	return &detectSyncDriftAction{}
}

type detectSyncDriftAction struct {
	action.BaseAction
}

func (i detectSyncDriftAction) Name() string {
	return "synchronize trust root repository"
}

func (i detectSyncDriftAction) CanHandle(ctx context.Context, instance *rhtasv1.Tuf) bool {
	c := meta.FindStatusCondition(instance.Status.Conditions, tufConstants.TrustRootSynced)

	if c != nil && c.Reason == state.Failure.String() && c.Message == ErrSyncJobFailed.Error() {
		// we might want to block new iterations here
		// user may unlock by removing the job manually
		_, err := job.GetJob(ctx, i.Client, instance.Namespace, syncJobName)
		return apierrors.IsNotFound(err)
	}

	return c != nil && c.Reason != tufConstants.SyncInProgress &&
		state.FromInstance(instance, constants.ReadyCondition) == state.Ready &&
		instance.Annotations[tufConstants.RepositoryVersionAnnotation] == tufConstants.TufVersionV1
}

func (i detectSyncDriftAction) Handle(ctx context.Context, instance *rhtasv1.Tuf) *action.Result {

	if result := i.cleanupOrphanedJob(ctx, instance); result != nil {
		return result
	}

	specComponents := rhtasv1.Components{
		Ctlog:  instance.Spec.Ctlog,
		Fulcio: instance.Spec.Fulcio,
		Rekor:  instance.Spec.Rekor,
		Tsa:    instance.Spec.Tsa,
	}
	// ensure that all have defalt targetName
	specComponents.SetDefaults()

	desired, err := trustroot.Resolve(ctx, i.Client, instance.Namespace, specComponents)
	if err != nil {
		if errors.Is(err, trustroot.ErrResolveBinding) {
			return i.Error(ctx, err, instance, metav1.Condition{
				Type:    tufConstants.TrustRootSynced,
				Status:  metav1.ConditionUnknown,
				Reason:  state.Pending.String(),
				Message: err.Error(),
			})
		} else {
			return i.Error(ctx, err, instance, metav1.Condition{
				Type:    tufConstants.TrustRootSynced,
				Status:  metav1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: err.Error(),
			})
		}
	}

	actual, err := trustroot.Resolve(ctx, i.Client, instance.Namespace, ptr.Deref(ptr.Deref(instance.Status.TrustRoot, rhtasv1.TrustRootStatus{}).Published, rhtasv1.Components{}))
	if err != nil {
		return i.Error(ctx, err, instance, metav1.Condition{
			Type:    tufConstants.TrustRootSynced,
			Status:  metav1.ConditionFalse,
			Reason:  state.Failure.String(),
			Message: err.Error(),
		})
	}

	if reflect.DeepEqual(desired, actual) {
		condition := meta.FindStatusCondition(instance.Status.Conditions, tufConstants.TrustRootSynced)
		if condition != nil && condition.Status == metav1.ConditionTrue && condition.ObservedGeneration == instance.Generation {
			return i.Continue()
		}
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               tufConstants.TrustRootSynced,
			Status:             metav1.ConditionTrue,
			Reason:             tufConstants.Synchronized,
			Message:            "Published trust root matches the desired bindings",
			ObservedGeneration: instance.Generation,
		})
		return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
	}

	// generate the diff
	patch, err := createJSONPatch(actual, desired, tufConstants.TufCliApiVersion)
	if err != nil {
		return i.Error(ctx, err, instance)
	}

	specComponentsAnnotation, err := json.Marshal(specComponents)
	if err != nil {
		return i.Error(ctx, err, instance)
	}

	job, err := traits.Apply(
		batchv1ac.Job(syncJobName, instance.Namespace),
		traits.Annotations[*batchv1ac.JobApplyConfiguration](map[string]string{
			tufObservedGenerationAnnotation: strconv.FormatInt(instance.Generation, 10),
			trustRootDesiredAnnotation:      string(specComponentsAnnotation),
			trustRootPatchAnnotation:        string(patch),
		}),
		traits.Labels[*batchv1ac.JobApplyConfiguration](labels.ForComponent(tufConstants.ComponentName, instance.Name)),
		ensureSyncJob(instance),
		traits.ControllerReference[*batchv1ac.JobApplyConfiguration](instance, i.Client),
		traits.WithJobPodSpecTraits(
			traits.Proxy([]string{syncJobName}),
			traits.GODEBUG(instance.GetAnnotations(), syncJobName),
			traits.SecurityContexts(syncJobName),
			traits.TrustedCA(instance.GetTrustedCA(), syncJobName),
			traits.ServiceAccount(tufConstants.RBACInitJobName),
		),
	)
	if err != nil {
		return i.Error(ctx, err, instance)
	}

	if err := i.Client.Apply(ctx, job); err != nil {
		return i.Error(ctx, err, instance)
	}

	meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
		Type:               tufConstants.TrustRootSynced,
		Status:             metav1.ConditionFalse,
		Reason:             tufConstants.SyncInProgress,
		Message:            fmt.Sprintf("TUF trust root synchronization job in progress: %s", syncJobName), // add job-name ref
		ObservedGeneration: instance.Generation,
	})

	return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
}

func createJSONPatch(actual, desired trustroot.ResolvedTrustRootDocument, apiVersion string) ([]byte, error) {
	actualJSON, err := json.Marshal(actual)
	if err != nil {
		return nil, err
	}

	desiredJSON, err := json.Marshal(desired)
	if err != nil {
		return nil, err
	}

	patch, err := jsonpatch.CreatePatch(actualJSON, desiredJSON)
	if err != nil {
		return nil, err
	}

	patch = slices.Insert(patch, 0, jsonpatch.NewOperation("test", "/apiVersion", apiVersion))
	if err := validatePatch(patch); err != nil {
		return nil, fmt.Errorf("invalid patch: %w", err)
	}

	return json.Marshal(patch)
}

func validatePatch(patch []jsonpatch.Operation) error {
	if len(patch) < 2 {
		return fmt.Errorf("patch must have at least 2 operations, first one is apiVersion test and all others are the actual patch part")
	} else if patch[0].Operation != "test" || patch[0].Path != "/apiVersion" {
		return fmt.Errorf("first operation must be apiVersion test")
	}
	for _, op := range patch {
		parts := strings.Split(op.Path, "/")

		switch op.Operation {
		case "replace":
			switch {
			case len(parts) < 5:
				return fmt.Errorf("replace operations are supported only on the component level (eg. /components/rekor/rekor.pub/*)")
			case parts[4] == "material":
				return fmt.Errorf("replace operation is not allowed on material path")
			}
		case "add":
			if len(parts) != 4 {
				return fmt.Errorf("add operations are supported only on the component level (eg. /components/rekor/rekor.pub)")
			}
		}
	}
	return nil
}

func ensureSyncJob(instance *rhtasv1.Tuf) traits.Trait[*batchv1ac.JobApplyConfiguration] {
	return func(job *batchv1ac.JobApplyConfiguration) error {
		const (
			keyVolumeName, keyVolumeMountPath                                      = "keys", "/var/run/keys"
			trustRootPatchVolumeName, trustRootPatchVolumeMountPath, patchFileName = "trust-root-patch", "/var/run/trust-root-patch", "patch.json"
		)
		keys := []string{"targets.pem", "timestamp.pem", "snapshot.pem"}

		container := corev1ac.Container().
			WithName(syncJobName).
			WithImage(images.Registry.Get(images.Tuf)).
			WithCommand("tufcli", "rhtas", "apply").
			WithArgs("--root", repositoryMountPath+"/root.json").
			WithArgs("--operator", tufConstants.OperatorName).
			WithArgs("--outdir", repositoryMountPath).
			WithArgs("--input", trustRootPatchVolumeMountPath+"/"+patchFileName).
			WithVolumeMounts(
				corev1ac.VolumeMount().WithName(tufConstants.VolumeName).WithMountPath(repositoryMountPath).WithReadOnly(false),
				corev1ac.VolumeMount().WithName(keyVolumeName).WithMountPath(keyVolumeMountPath).WithReadOnly(false),
				corev1ac.VolumeMount().WithName(trustRootPatchVolumeName).WithMountPath(trustRootPatchVolumeMountPath),
			)

		keySecret := corev1ac.SecretVolumeSource().WithSecretName(instance.Spec.RootKeySecretRef.Name)
		for _, key := range keys {
			container.WithArgs("--key", keyVolumeMountPath+"/"+key)
			keySecret.WithItems(corev1ac.KeyToPath().WithKey(key).WithPath(key))
		}

		podSpec := corev1ac.PodSpec().
			WithRestartPolicy(v1.RestartPolicyNever).
			WithContainers(container).
			WithAffinity(corev1ac.Affinity().WithPodAffinity(corev1ac.PodAffinity().
				WithRequiredDuringSchedulingIgnoredDuringExecution(corev1ac.PodAffinityTerm().
					WithLabelSelector(metav1ac.LabelSelector().WithMatchLabels(labels.For(tufConstants.ComponentName, tufConstants.DeploymentName, instance.Name))).
					WithTopologyKey("kubernetes.io/hostname")))).
			WithVolumes(
				corev1ac.Volume().WithName(tufConstants.VolumeName).
					WithPersistentVolumeClaim(corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(instance.Status.PvcName)),
				corev1ac.Volume().WithName(keyVolumeName).WithSecret(keySecret),
				corev1ac.Volume().WithName(trustRootPatchVolumeName).WithDownwardAPI(
					corev1ac.DownwardAPIVolumeSource().WithItems(
						corev1ac.DownwardAPIVolumeFile().
							WithPath(patchFileName).
							WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath(fmt.Sprintf("metadata.annotations['%s']", trustRootPatchAnnotation))),
					),
				),
			)

		job.WithSpec(batchv1ac.JobSpec().
			WithParallelism(1).
			WithCompletions(1).
			WithBackoffLimit(5).
			WithTemplate(corev1ac.PodTemplateSpec().WithLabels(job.Labels).WithAnnotations(job.Annotations).WithSpec(podSpec)))

		return nil
	}
}

func (i detectSyncDriftAction) cleanupOrphanedJob(ctx context.Context, instance *rhtasv1.Tuf) *action.Result {
	j, err := job.GetJob(ctx, i.Client, instance.Namespace, syncJobName)

	switch {
	case apierrors.IsNotFound(err):
		return i.Continue()
	case err != nil:
		return i.Error(ctx, err, instance)
	case !metav1.IsControlledBy(j, instance):
		i.Recorder.Eventf(instance, j, v1.EventTypeWarning, "JobNotControlled by Tuf instance", "Removed orphaned job", "Job %s/%s is not controlled by Tuf instance %s/%s", j.Namespace, j.Name, instance.Namespace, instance.Name)
		return i.Error(ctx, fmt.Errorf("job %s/%s is not controlled by Tuf instance %s/%s", j.Namespace, j.Name, instance.Namespace, instance.Name), instance, metav1.Condition{
			Type:    tufConstants.TrustRootSynced,
			Status:  metav1.ConditionFalse,
			Reason:  state.Failure.String(),
			Message: fmt.Sprintf("Blocked: job %s/%s is not controlled by Tuf instance %s/%s", j.Namespace, j.Name, instance.Namespace, instance.Name),
		})
	case !j.DeletionTimestamp.IsZero():
		return i.RequeueAfter(2 * time.Second)
	}

	generation, err := syncJobGeneration(j)
	if err != nil {
		return i.Error(ctx, err, instance)
	}

	if published := instance.Status.TrustRoot; published != nil && published.PublishedTargetsVersion > 0 && job.IsCompleted(*j) && !job.IsFailed(*j) {
		version, err := getTargetVersion(ctx, i.Client, j)
		if err != nil {
			return i.Error(ctx, err, instance)
		}
		if version <= published.PublishedTargetsVersion {
			// jobs target version is not greater than the published version - drop the job, no-op
			if err := deleteSyncJob(ctx, i.Client, j); err != nil {
				return i.Error(ctx, err, instance)
			}
			return i.RequeueAfter(2 * time.Second)
		}
	}

	instance.SetCondition(metav1.Condition{
		Type:               tufConstants.TrustRootSynced,
		Status:             metav1.ConditionFalse,
		Reason:             tufConstants.SyncInProgress,
		Message:            "Existing sync job awaiting result processing",
		ObservedGeneration: generation,
	})
	if _, err := i.PersistStatus(ctx, instance); err != nil {
		return i.Error(ctx, err, instance)
	}
	return i.Return()
}
