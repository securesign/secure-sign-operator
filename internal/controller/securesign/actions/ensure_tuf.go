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
			spec := instance.Spec.Tuf.DeepCopy()
			siblingRef := rhtasv1.ServiceReference{Ref: &rhtasv1.ServiceReferenceRef{Name: instance.Name, Namespace: instance.Namespace}, URL: ""}
			spec.Rekor = defaultLegacyBinding(spec.Rekor, rhtasv1.TufKeyRekor, siblingRef)
			spec.Fulcio = defaultLegacyBindingWithOIDC(spec.Fulcio, rhtasv1.TufKeyFulcio, siblingRef)
			spec.Ctlog = defaultLegacyBinding(spec.Ctlog, rhtasv1.TufKeyCTFE, siblingRef)
			if instance.Spec.TimestampAuthority != nil {
				spec.Tsa = defaultLegacyBinding(spec.Tsa, rhtasv1.TufKeyTSA, siblingRef)
			}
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
	objectStatus := meta.FindStatusCondition(object.Status.Conditions, constants.ReadyCondition)
	if objectStatus == nil {
		// not initialized yet, wait for update
		return i.Continue()
	}

	switch {
	case !meta.IsStatusConditionPresentAndEqual(instance.Status.Conditions, TufCondition, objectStatus.Status):
		meta.SetStatusCondition(&instance.Status.Conditions, v1.Condition{
			Type:   TufCondition,
			Status: objectStatus.Status,
			Reason: objectStatus.Reason,
		})
	case instance.Status.TufStatus.URL != object.Status.URL:
		instance.Status.TufStatus.URL = object.Status.URL
	case meta.IsStatusConditionTrue(instance.Status.Conditions, TufCondition) && meta.IsStatusConditionPresentAndEqual(object.Status.Conditions, tufConstants.TrustRootSynced, v1.ConditionFalse):
		synchronized := meta.FindStatusCondition(object.Status.Conditions, tufConstants.TrustRootSynced)
		meta.SetStatusCondition(&instance.Status.Conditions, v1.Condition{
			Type:    TufCondition,
			Status:  v1.ConditionFalse,
			Reason:  synchronized.Reason,
			Message: synchronized.Message,
		})
	default:
		return i.Continue()
	}

	return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
}

// [backwards compatibility] set explicit bindings and bypass the autoloading. This is called only on objects created on 1.5.x release (targetName is defaulted on create otherwise)
func defaultLegacyBinding(bindings []rhtasv1.TrustRootBinding, name string, siblingRef rhtasv1.ServiceReference) []rhtasv1.TrustRootBinding {
	if len(bindings) != 1 || bindings[0].TargetName != "" {
		// this is not case of 1.5.x release, return as is
		// - never 0 (defaulted on create)
		// - never > 1 (multiple bindings are not supported)
		// - targetName is set on create on newer releases
		return bindings
	}

	b := &bindings[0]
	b.TargetName = name
	if b.SecretRef == nil && b.Ref == nil {
		// prompt to autoload -> set explicit binding
		b.ServiceReference = *siblingRef.DeepCopy()
	}
	return bindings
}

func defaultLegacyBindingWithOIDC(bindings []rhtasv1.TrustRootBindingWithOIDC, name string, siblingRef rhtasv1.ServiceReference) []rhtasv1.TrustRootBindingWithOIDC {
	if len(bindings) != 1 || bindings[0].TargetName != "" {
		// this is not case of 1.5.x release, return as is
		// - never 0 (defaulted on create)
		// - never > 1 (multiple bindings are not supported)
		// - targetName is set on create on newer releases
		return bindings
	}

	b := &bindings[0]
	b.TargetName = name
	if b.SecretRef == nil && b.Ref == nil {
		// prompt to autoload -> set explicit binding
		b.ServiceReference = *siblingRef.DeepCopy()
	}
	return bindings
}
