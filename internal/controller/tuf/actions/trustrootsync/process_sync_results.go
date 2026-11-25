package trustrootsync

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/controller/traits"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/utils/kubernetes/job"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreac "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var terminatedMessage struct {
	Targets struct {
		Version int64 `json:"version"`
	} `json:"targets"`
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
		return i.Error(ctx, err, instance)
	}

	switch {
	case !job.IsCompleted(*j):
		return i.RequeueAfter(5 * time.Second)
	case job.IsFailed(*j):
		// delete job to unlock new iteration and orphan pods for debugging
		if err := i.deleteSyncJob(ctx, j, metav1.DeletePropagationOrphan); err != nil {
			return i.Error(ctx, err, instance)
		}
		return i.Error(ctx, fmt.Errorf("sync job failed"), instance)
	default:
		observedGeneration, err := strconv.ParseInt(j.Annotations[tufObservedGenerationAnnotation], 10, 64)
		if err != nil {
			i.Recorder.Eventf(instance, j, v1.EventTypeWarning, "TrustRootSyncFailure", "TufObservedGeneration", fmt.Sprintf("%s cannot be parsed to int - remove Job and retry", tufObservedGenerationAnnotation))
			if delErr := i.deleteSyncJob(ctx, j, metav1.DeletePropagationBackground); delErr != nil {
				return i.Error(ctx, delErr, instance)
			}
			return i.Error(ctx, fmt.Errorf("failed to parse observed generation: %w", err), instance)
		}

		desired, ok := j.Annotations[trustRootDesiredAnnotation]
		if !ok {
			i.Recorder.Eventf(instance, j, v1.EventTypeWarning, "TrustRootSyncFailure", "TrustRootDesiredAnnotationNotFound", fmt.Sprintf("%s annotation not found - remove Job and retry", trustRootDesiredAnnotation))
			if delErr := i.deleteSyncJob(ctx, j, metav1.DeletePropagationBackground); delErr != nil {
				return i.Error(ctx, delErr, instance)
			}
			return i.Error(ctx, fmt.Errorf("trust root desired annotation not found"), instance)
		}

		components := &rhtasv1.Components{}
		if err := json.Unmarshal([]byte(desired), components); err != nil {
			i.Recorder.Eventf(instance, j, v1.EventTypeWarning, "TrustRootSyncFailure", "Failed to unmarshal trust root desired annotation", err.Error())
			if delErr := i.deleteSyncJob(ctx, j, metav1.DeletePropagationBackground); delErr != nil {
				return i.Error(ctx, delErr, instance)
			}
			return i.Error(ctx, fmt.Errorf("failed to unmarshal trust root desired annotation: %w", err), instance)
		}

		// go limitation - can't for cycle over trustroot.TrustRootBinder interface so we need to materialize bindings for each component type
		if err := materializeBindings(ctx, i.Client, instance, trustroot.CTFE, components.Ctlog, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize ctlog bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, trustroot.Rekor, components.Rekor, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize rekor bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, trustroot.Fulcio, components.Fulcio, trustroot.MaterializeBindingWithOidcIssuers); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize fulcio bindings: %w", err), instance)
		}
		if err := materializeBindings(ctx, i.Client, instance, trustroot.TSA, components.Tsa, trustroot.MaterializeBinding); err != nil {
			return i.Error(ctx, fmt.Errorf("failed to materialize bindings: %w", err), instance)
		}

		if instance.Status.TrustRoot == nil {
			instance.Status.TrustRoot = &rhtasv1.TrustRootStatus{}
		}
		instance.Status.TrustRoot.Published = components
		instance.Status.TrustRoot.LastPublishTime = j.Status.CompletionTime
		instance.Status.TrustRoot.PublishedTargetsVersion, err = i.getTargetVersion(ctx, j)
		if err != nil {
			return i.Error(ctx, fmt.Errorf("failed to get target version: %w", err), instance)
		}
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               tufConstants.TrustRootSynced,
			Status:             metav1.ConditionTrue,
			Reason:             tufConstants.Synchronized,
			Message:            fmt.Sprintf("Trust root synchronized by job: %s", j.Name),
			ObservedGeneration: observedGeneration,
		})

		if err := i.deleteSyncJob(ctx, j, metav1.DeletePropagationBackground); err != nil {
			return i.Error(ctx, err, instance)
		}

		return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
	}

}

func (i processSyncResultsAction) deleteSyncJob(ctx context.Context, j *batchv1.Job, policy metav1.DeletionPropagation) error {
	if err := client.IgnoreNotFound(i.Client.Delete(ctx, j, client.PropagationPolicy(policy))); err != nil {
		return fmt.Errorf("delete sync job: %w", err)
	}
	return nil
}

func (i processSyncResultsAction) getTargetVersion(ctx context.Context, j *batchv1.Job) (int64, error) {
	pods, err := job.FindSuceededPods(ctx, i.Client, *j)
	if err != nil || len(pods) != 1 {
		return -1, fmt.Errorf("failed to find succeeded pods: %w", err)
	}
	result := pods[0].Status.ContainerStatuses[0].State.Terminated.Message
	if result == "" {
		return -1, fmt.Errorf("no result in terminated message")
	}
	if err := json.Unmarshal([]byte(result), &terminatedMessage); err != nil {
		return -1, err
	}
	return terminatedMessage.Targets.Version, nil
}

func materializeBindings[T trustroot.TrustRootBinder](ctx context.Context, c client.Client, instance *rhtasv1.Tuf, component trustroot.ComponentKey, components []T, updateFunc func(b *T, ref *rhtasv1.SecretKeySelector, resolved trustroot.ResolvedBinding)) error {
	for i, binding := range components {
		if binding.GetServiceRef().Ref == nil || binding.GetServiceRef().Ref.Name == "" {
			continue
		}

		resolved, err := trustroot.ResolveBinding(ctx, c, instance.Namespace, component, binding)
		if err != nil {
			return fmt.Errorf("resolve binding %T: %w", binding, err)
		}
		targetName := strings.ReplaceAll(binding.GetName(), "_", "-")

		secret, err := traits.Apply(coreac.Secret(targetName, instance.Namespace).WithImmutable(true).WithData(map[string][]byte{
			binding.GetName(): []byte(resolved.TrustMaterial),
		}),
			traits.Labels[*coreac.SecretApplyConfiguration](labels.ForComponent(tufConstants.ComponentName, instance.Name)),
		)
		if err != nil {
			return fmt.Errorf("apply secret %T: %w", binding, err)
		}

		if err := c.Apply(ctx, secret); err != nil {
			return fmt.Errorf("apply secret %T: %w", binding, err)
		}

		updateFunc(&components[i], &rhtasv1.SecretKeySelector{
			LocalObjectReference: rhtasv1.LocalObjectReference{
				Name: targetName,
			},
			Key: binding.GetName(),
		}, resolved)
	}
	return nil
}
