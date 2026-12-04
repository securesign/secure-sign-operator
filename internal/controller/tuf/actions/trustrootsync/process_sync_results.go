package trustrootsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	patchapply "github.com/evanphx/json-patch/v5"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/controller/traits"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"github.com/securesign/operator/internal/utils/kubernetes/job"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var ErrSyncJobFailed = errors.New("trustRoot synchronization job failed. Remove the job manually to unlock new iterations")

type jobInfo struct {
	DesiredSpec *rhtasv1.Components
	Patch       []byte
}

func NewProcessSyncResultsAction() action.Action[*rhtasv1.Tuf] {
	return &processSyncResultsAction{}
}

type processSyncResultsAction struct {
	action.BaseAction
}

func (i processSyncResultsAction) Name() string {
	return "process sync job results"
}

func (i processSyncResultsAction) CanHandle(_ context.Context, instance *rhtasv1.Tuf) bool {
	c := meta.FindStatusCondition(instance.Status.Conditions, tufConstants.TrustRootSynced)
	return c != nil && c.Status == metav1.ConditionFalse && c.Reason == tufConstants.SyncInProgress
}

func (i processSyncResultsAction) Handle(ctx context.Context, instance *rhtasv1.Tuf) *action.Result {
	j, err := job.GetJob(ctx, i.Client, instance.Namespace, syncJobName)
	if err != nil {
		if apierrors.IsNotFound(err) {
			var generation int64
			if condition := meta.FindStatusCondition(instance.Status.Conditions, tufConstants.TrustRootSynced); condition != nil {
				generation = condition.ObservedGeneration
			}
			return i.Error(ctx, err, instance, metav1.Condition{
				Type:               tufConstants.TrustRootSynced,
				Status:             metav1.ConditionFalse,
				Reason:             state.Failure.String(),
				Message:            "trustRoot synchronization job not found",
				ObservedGeneration: generation,
			})
		}
		return i.Error(ctx, err, instance)
	}
	if !metav1.IsControlledBy(j, instance) {
		return i.Error(ctx, fmt.Errorf("job %s/%s is not controlled by Tuf %s/%s", j.Namespace, j.Name, instance.Namespace, instance.Name), instance)
	}
	if !j.DeletionTimestamp.IsZero() {
		return i.RequeueAfter(2 * time.Second)
	}

	generation, err := syncJobGeneration(j)
	if err != nil {
		return i.Error(ctx, err, instance)
	}

	switch {
	case !job.IsCompleted(*j):
		return i.RequeueAfter(5 * time.Second)
	case job.IsFailed(*j):
		// keep job the to block new iterations
		instance.SetCondition(metav1.Condition{
			Type:               tufConstants.TrustRootSynced,
			Status:             metav1.ConditionFalse,
			Reason:             state.Failure.String(),
			Message:            ErrSyncJobFailed.Error(),
			ObservedGeneration: generation,
		})
		return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
	default:
		info, err := resolveFromAnnotations(j.Annotations)
		if err != nil {
			i.Recorder.Eventf(instance, j, v1.EventTypeWarning, "TrustRootSyncFailure", "Failed to resolve job info", err.Error())
			if deleteErr := deleteSyncJob(ctx, i.Client, j); deleteErr != nil {
				return i.Error(ctx, errors.Join(err, deleteErr), instance)
			}
			err := fmt.Errorf("failed to resolve job info from annotations: %w", err)
			return i.Error(ctx, err, instance, metav1.Condition{
				Type:               tufConstants.TrustRootSynced,
				Status:             metav1.ConditionFalse,
				Reason:             state.Failure.String(),
				Message:            err.Error(),
				ObservedGeneration: generation,
			})
		}

		version, err := getTargetVersion(ctx, i.Client, j)
		if err != nil {
			return i.Error(ctx, fmt.Errorf("failed to get target version: %w", err), instance)
		}
		if published := instance.Status.TrustRoot; published != nil && version <= published.PublishedTargetsVersion {
			// Drift detection will clean up the Job before evaluating the current spec.
			instance.SetCondition(metav1.Condition{
				Type:               tufConstants.TrustRootSynced,
				Status:             metav1.ConditionUnknown,
				Reason:             state.Pending.String(),
				Message:            "Sync job result already recorded or superseded",
				ObservedGeneration: generation,
			})
			return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
		}

		// no refs are expected - use Resolve just to convert type
		status, err := trustroot.Resolve(ctx, i.Client, instance.Namespace, ptr.Deref(ptr.Deref(instance.Status.TrustRoot, rhtasv1.TrustRootStatus{}).Published, rhtasv1.Components{}))
		if err != nil {
			return i.Error(ctx, fmt.Errorf("failed to resolve trust root status: %w", err), instance)
		}

		expected, err := applyPatch(status, string(info.Patch))
		if err != nil {
			return i.Error(ctx, fmt.Errorf("failed to apply patch: %w", err), instance)
		}

		// go limitation - can't for cycle over trustroot.TrustRootBinder interface so we need to materialize bindings for each component type
		if err := materializeBindings(ctx, i.Client, instance, info.DesiredSpec.Ctlog, expected.Components.Ctlog, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize ctlog bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, info.DesiredSpec.Rekor, expected.Components.Rekor, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize rekor bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, info.DesiredSpec.Fulcio, expected.Components.Fulcio, trustroot.MaterializeBindingWithOidcIssuers); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize fulcio bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, info.DesiredSpec.Tsa, expected.Components.Tsa, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize bindings: %w", err), instance)
		}

		if instance.Status.TrustRoot == nil {
			instance.Status.TrustRoot = &rhtasv1.TrustRootStatus{}
		}
		instance.Status.TrustRoot.Published = info.DesiredSpec
		instance.Status.TrustRoot.LastPublishTime = j.Status.CompletionTime
		instance.Status.TrustRoot.PublishedTargetsVersion = version
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               tufConstants.TrustRootSynced,
			Status:             metav1.ConditionTrue,
			Reason:             tufConstants.Synchronized,
			Message:            fmt.Sprintf("Trust root synchronized by job: %s", j.Name),
			ObservedGeneration: generation,
		})

		changed, err := i.PersistStatus(ctx, instance)
		if err != nil {
			return i.Error(ctx, fmt.Errorf("failed to persist status: %w", err), instance)
		}
		// clean job to unlock new iterations
		if err := deleteSyncJob(ctx, i.Client, j); err != nil {
			return i.Error(ctx, err, instance)
		}

		if changed {
			return i.Return()
		}
		return i.Continue()
	}

}

func resolveFromAnnotations(annotations map[string]string) (jobInfo, error) {
	info := jobInfo{
		DesiredSpec: &rhtasv1.Components{},
	}
	desired, ok := annotations[trustRootDesiredAnnotation]
	if !ok {
		return info, fmt.Errorf("%s annotation not found", trustRootDesiredAnnotation)
	}
	if err := json.Unmarshal([]byte(desired), &info.DesiredSpec); err != nil {
		return info, fmt.Errorf("failed to unmarshal trust root desired annotation: %w", err)
	}

	patch, ok := annotations[trustRootPatchAnnotation]
	if !ok {
		return jobInfo{}, fmt.Errorf("%s annotation not found", trustRootPatchAnnotation)
	}
	info.Patch = []byte(patch)

	return info, nil
}

func applyPatch(status trustroot.ResolvedTrustRootDocument, patchString string) (*trustroot.ResolvedTrustRootDocument, error) {
	patch, err := patchapply.DecodePatch([]byte(patchString))
	if err != nil {
		return nil, err
	}

	resolved, err := json.Marshal(status)
	if err != nil {
		return nil, err
	}
	resolved, err = patch.Apply(resolved)
	if err != nil {
		return nil, err
	}
	resolvedTrustRootDocument := trustroot.ResolvedTrustRootDocument{}
	if err := json.Unmarshal(resolved, &resolvedTrustRootDocument); err != nil {
		return nil, err
	}
	return &resolvedTrustRootDocument, nil
}

func materializeBindings[T trustroot.TrustRootBinder](ctx context.Context, c client.Client, instance *rhtasv1.Tuf, spec []T, expected map[string]trustroot.ResolvedBinding, updateFunc func(b *T, ref *rhtasv1.SecretKeySelector, resolved trustroot.ResolvedBinding)) error {
	for i, binding := range spec {
		var (
			found trustroot.ResolvedBinding
			ok    bool
		)
		found, ok = expected[binding.GetName()]
		if !ok {
			return fmt.Errorf("binding %s not found in expected", binding.GetName())
		}

		if binding.GetSecretRef() != nil {
			var (
				secret *v1.Secret
				err    error
			)
			if secret, err = kubernetes.GetSecret(ctx, c, instance.Namespace, binding.GetSecretRef().Name); err != nil {
				return fmt.Errorf("get secret: %w", err)
			}

			// create immutable snapshot of the secret if it is immutable
			if ptr.Deref(secret.Immutable, false) {
				if bytes.Equal(secret.Data[binding.GetSecretRef().Key], []byte(found.TrustMaterial)) {
					continue
				} else {
					return fmt.Errorf("secret data does not match expected")
				}
			}
		}

		// we need to materialize the secret binding

		secretName := strings.ReplaceAll(binding.GetName(), "_", "-")

		secret, err := traits.Apply(coreac.Secret("", instance.Namespace).WithGenerateName(secretName+"-").WithImmutable(true).WithData(map[string][]byte{
			binding.GetName(): []byte(found.TrustMaterial),
		}),
			traits.Labels[*coreac.SecretApplyConfiguration](labels.ForComponent(tufConstants.ComponentName, instance.Name)),
		)
		if err != nil {
			return fmt.Errorf("apply secret %T: %w", binding, err)
		}

		if created, err := kubernetes.Create(ctx, c, secret); err != nil {
			return fmt.Errorf("create secret %T: %w", binding, err)
		} else {
			secretName = created.GetName()
		}

		updateFunc(&spec[i], &rhtasv1.SecretKeySelector{
			LocalObjectReference: rhtasv1.LocalObjectReference{
				Name: secretName,
			},
			Key: binding.GetName(),
		}, found)
	}
	return nil
}
