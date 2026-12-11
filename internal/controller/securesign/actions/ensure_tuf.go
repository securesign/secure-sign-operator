package actions

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/state"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"github.com/securesign/operator/internal/utils/kubernetes/ensure"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func NewTufAction() action.Action[*rhtasv1.Securesign] {
	return &tufAction{}
}

type tufAction struct {
	action.BaseAction
}

func (i tufAction) Name() string {
	return "create tuf"
}

func (i tufAction) CanHandle(context.Context, *rhtasv1.Securesign) bool {
	return true
}

func (i tufAction) Handle(ctx context.Context, instance *rhtasv1.Securesign) *action.Result {
	var (
		err    error
		result controllerutil.OperationResult
		l      = labels.For(tufConstants.ComponentName, instance.Name, instance.Name)
		tuf    = &rhtasv1.Tuf{
			ObjectMeta: v1.ObjectMeta{
				Name:      instance.Name,
				Namespace: instance.Namespace,
			},
		}
	)

	if result, err = kubernetes.CreateOrUpdate(ctx, i.Client,
		tuf,
		ensure.ControllerReference[*rhtasv1.Tuf](instance, i.Client),
		ensure.Labels[*rhtasv1.Tuf](slices.Collect(maps.Keys(l)), l),
		ensure.Annotations[*rhtasv1.Tuf](annotations.InheritableAnnotations, instance.Annotations),
		func(object *rhtasv1.Tuf) error {
			instance.SetDefaults()
			spec := instance.Spec.Tuf.DeepCopy()
			spec.SetDefaults()
			object.Spec = *spec
			return nil
		},
	); err != nil {
		return i.Error(ctx, fmt.Errorf("could not create Tuf: %w", err), instance,
			v1.Condition{
				Type:    TufCondition,
				Status:  v1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: err.Error(),
			})
	}

	if result != controllerutil.OperationResultNone {
		meta.SetStatusCondition(&instance.Status.Conditions, v1.Condition{
			Type:    TufCondition,
			Status:  v1.ConditionFalse,
			Reason:  state.Creating.String(),
			Message: "Tuf resource created " + tuf.Name,
		})
		return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
	}

	return i.CopyStatus(ctx, tuf, instance)
}

func (i tufAction) CopyStatus(ctx context.Context, object *rhtasv1.Tuf, instance *rhtasv1.Securesign) *action.Result {
	status := meta.FindStatusCondition(object.Status.Conditions, constants.ReadyCondition)
	if status == nil {
		return i.Continue()
	}

	if status.Status == v1.ConditionTrue {
		synced := meta.FindStatusCondition(object.Status.Conditions, tufConstants.TrustRootSynced)
		switch {
		case synced == nil || (synced.Status == v1.ConditionTrue && synced.ObservedGeneration != object.Generation):
			status = &v1.Condition{
				Status:  v1.ConditionUnknown,
				Reason:  state.Pending.String(),
				Message: "Waiting for TUF trust root synchronization",
			}
		case synced.Status != v1.ConditionTrue:
			status = synced
		}
	}

	changed := meta.SetStatusCondition(&instance.Status.Conditions, v1.Condition{
		Type:    TufCondition,
		Status:  status.Status,
		Reason:  status.Reason,
		Message: status.Message,
	})
	if !changed && instance.Status.TufStatus.URL == object.Status.URL {
		return i.Continue()
	}

	instance.Status.TufStatus.URL = object.Status.URL
	return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
}
