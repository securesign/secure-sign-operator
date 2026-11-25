package trustrootsync

import (
	"context"
	"fmt"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/apis"
	"github.com/securesign/operator/internal/constants"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"github.com/securesign/operator/internal/serviceresolver"
	"github.com/securesign/operator/internal/state"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

var ErrorBaseline = fmt.Errorf("failed to set declarative TUF baseline")

func NewBaselineAction() action.Action[*rhtasv1.Tuf] {
	return &baselineAction{}
}

type baselineAction struct {
	action.BaseAction
}

func (i baselineAction) Name() string {
	return "set declarative TUF baseline"
}

func (i baselineAction) CanHandle(_ context.Context, instance *rhtasv1.Tuf) bool {
	return meta.IsStatusConditionTrue(instance.GetConditions(), tufConstants.RepositoryCondition) &&
		instance.Annotations[tufConstants.RepositoryVersionAnnotation] == tufConstants.TufVersionV1 &&
		instance.Status.TrustRoot == nil &&
		state.FromInstance(instance, constants.ReadyCondition) == state.Ready
}

func (i baselineAction) Handle(ctx context.Context, instance *rhtasv1.Tuf) *action.Result {
	published, err := i.reconstructPublished(ctx, instance)
	if err != nil {
		err = fmt.Errorf("failed to construct baseline: %w", err)
		return i.Error(ctx, err, instance, metav1.Condition{
			Type:    tufConstants.TrustRootSynced,
			Status:  metav1.ConditionFalse,
			Reason:  state.Failure.String(),
			Message: err.Error(),
		})
	}
	instance.Status.TrustRoot = &rhtasv1.TrustRootStatus{Published: published}
	instance.Status.Keys = nil

	meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
		Type:               tufConstants.TrustRootSynced,
		Status:             metav1.ConditionUnknown,
		Reason:             state.Pending.String(),
		Message:            "TUF baseline set",
		ObservedGeneration: instance.Generation,
	})

	return i.ReturnOnChange(i.PersistStatus)(ctx, instance)
}

func (i baselineAction) reconstructPublished(ctx context.Context, instance *rhtasv1.Tuf) (*rhtasv1.Components, error) {
	resolveURL := func(source trustroot.TrustRootBinder, component apis.AddressableConditionAware) (string, error) {
		return serviceresolver.ResolveExternalServiceUrl(ctx, i.Client, source, instance.Namespace, component)
	}

	published := &rhtasv1.Components{}
	for _, key := range instance.Status.Keys {
		binding := rhtasv1.TrustRootBinding{
			TargetName: key.Name,
			SecretRef:  key.SecretRef.DeepCopy(),
		}
		var err error
		switch key.Name {
		case rhtasv1.TufKeyCTFE:
			binding.URL, err = resolveURL(trustroot.FirstBinding(instance.Spec.Ctlog), &rhtasv1.CTlog{})
			published.Ctlog = append(published.Ctlog, binding)
		case rhtasv1.TufKeyFulcio:
			fulcio := &rhtasv1.Fulcio{}
			binding.URL, err = resolveURL(trustroot.FirstBinding(instance.Spec.Fulcio), fulcio)
			if err != nil {
				break
			}
			var issuers []string
			issuers, err = trustroot.ResolveOIDCIssuers(ctx, i.Client, instance.Namespace, trustroot.FirstBinding(instance.Spec.Fulcio), fulcio)
			published.Fulcio = append(published.Fulcio, rhtasv1.TrustRootBindingWithOIDC{
				TrustRootBinding: binding,
				OIDCIssuers:      issuers,
			})
		case rhtasv1.TufKeyRekor:
			binding.URL, err = resolveURL(trustroot.FirstBinding(instance.Spec.Rekor), &rhtasv1.Rekor{})
			published.Rekor = append(published.Rekor, binding)
		case rhtasv1.TufKeyTSA:
			binding.URL, err = resolveURL(trustroot.FirstBinding(ptr.Deref(instance.Spec.Tsa, nil)), &rhtasv1.TimestampAuthority{})
			published.Tsa = append(published.Tsa, binding)
		}
		if err != nil {
			return nil, fmt.Errorf("reconstruct legacy target %q: %w", key.Name, err)
		}
	}
	return published, nil
}
