package trustrootsync

import (
	"context"
	"fmt"
	"net/url"
	"slices"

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

	for _, b := range slices.Concat(instance.Spec.Ctlog, trustroot.AsTrustRootBindings(instance.Spec.Fulcio), instance.Spec.Rekor, instance.Spec.Tsa) {
		if b.SecretRef == nil && b.Ref == nil {
			err := fmt.Errorf("invalid %s binding: missing secret ref or sibling ref", b.TargetName)
			return i.Error(ctx, err, instance, metav1.Condition{
				Type:    tufConstants.TrustRootSynced,
				Status:  metav1.ConditionFalse,
				Reason:  state.Failure.String(),
				Message: fmt.Sprintf("unable to set baseline: %s", err),
			})
		}
	}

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
	for _, k := range instance.Status.Keys {
		meta.RemoveStatusCondition(&instance.Status.Conditions, k.Name)
	}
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

func (i baselineAction) reconstructPublished(ctx context.Context, instance *rhtasv1.Tuf) (*rhtasv1.TrustRootSnapshot, error) {
	published := &rhtasv1.TrustRootSnapshot{}
	for _, key := range instance.Status.Keys {
		appendBinding := func(spec []rhtasv1.TrustRootBinding, component apis.AddressableConditionAware, bindings *[]rhtasv1.TrustRootBinding) error {
			source, found := trustroot.FindLegacyBinding(spec, key.Name)
			if !found {
				return nil
			}
			source.TargetName = key.Name
			binding, err := i.resolvePublishedBinding(ctx, instance.Namespace, key, source, component)
			if err != nil {
				return err
			}
			*bindings = append(*bindings, binding)
			return nil
		}

		var err error
		switch key.Name {
		case rhtasv1.TufKeyCTFE:
			err = appendBinding(instance.Spec.Ctlog, &rhtasv1.CTlog{}, &published.Ctlog)
		case rhtasv1.TufKeyFulcio:
			source, found := trustroot.FindLegacyBinding(instance.Spec.Fulcio, key.Name)
			if !found {
				continue
			}
			source.TargetName = key.Name
			fulcio := &rhtasv1.Fulcio{}
			var binding rhtasv1.TrustRootBinding
			binding, err = i.resolvePublishedBinding(ctx, instance.Namespace, key, source, fulcio)
			if err != nil {
				break
			}
			issuers := append([]string(nil), source.OIDCIssuers...)
			if source.Ref != nil && source.Ref.Name != "" {
				issuers, err = trustroot.ResolveOIDCIssuers(ctx, i.Client, instance.Namespace, source, fulcio)
			}
			published.Fulcio = append(published.Fulcio, rhtasv1.TrustRootBindingWithOIDC{
				TrustRootBinding: binding,
				OIDCIssuers:      issuers,
			})
		case rhtasv1.TufKeyRekor:
			err = appendBinding(instance.Spec.Rekor, &rhtasv1.Rekor{}, &published.Rekor)
		case rhtasv1.TufKeyTSA:
			err = appendBinding(instance.Spec.Tsa, &rhtasv1.TimestampAuthority{}, &published.Tsa)
		}
		if err != nil {
			return nil, fmt.Errorf("reconstruct legacy target %q: %w", key.Name, err)
		}
	}
	return published, nil
}

func (i baselineAction) resolvePublishedBinding(ctx context.Context, namespace string, key rhtasv1.TufKeyStatus, source trustroot.TrustRootBinder, component apis.AddressableConditionAware) (rhtasv1.TrustRootBinding, error) {
	binding := rhtasv1.TrustRootBinding{TargetName: key.Name}
	if trustroot.IsNameOnlyBinding(source) {
		return binding, nil
	}
	binding.SecretRef = key.SecretRef.DeepCopy()

	ref := source.GetServiceRef()
	if ref.Ref == nil || ref.Ref.Name == "" {
		address, err := url.Parse(ref.URL)
		if err != nil {
			return binding, err
		}
		if address.Hostname() == "" {
			return binding, fmt.Errorf("binding requires an explicit service reference or URL with a hostname")
		}
		binding.URL = address.String()
		return binding, nil
	}

	var err error
	binding.URL, err = serviceresolver.ResolveExternalServiceUrl(ctx, i.Client, source, namespace, component)
	return binding, err
}
