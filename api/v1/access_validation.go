package v1

import (
	"context"
	"fmt"
	"slices"

	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	resFulcios              = "fulcios"
	resRekors               = "rekors"
	resCtlogs               = "ctlogs"
	resTufs                 = "tufs"
	resTrillians            = "trillians"
	resTimestampAuthorities = "timestampauthorities"
)

// +kubebuilder:object:generate=false
//
//nolint:kubeapilinter // internal helper, not an API type
type accessCheck struct {
	path  *field.Path
	attrs authorizationv1.ResourceAttributes
}

type accessChecker interface {
	client.Object
	accessChecks() []accessCheck
}

// +kubebuilder:object:generate=false
//
//nolint:kubeapilinter // internal helper, not an API type
type accessValidator[T accessChecker] struct {
	client client.Client
}

func (v *accessValidator[T]) ValidateCreate(ctx context.Context, obj T) (admission.Warnings, error) {
	return nil, validateAccess(ctx, v.client, obj.accessChecks())
}

func (v *accessValidator[T]) ValidateUpdate(ctx context.Context, _, newObj T) (admission.Warnings, error) {
	return nil, validateAccess(ctx, v.client, newObj.accessChecks())
}

func (v *accessValidator[T]) ValidateDelete(context.Context, T) (admission.Warnings, error) {
	return nil, nil
}

func validateAccess(ctx context.Context, c client.Client, checks []accessCheck) error {
	if len(checks) == 0 {
		return nil
	}
	results := map[authorizationv1.ResourceAttributes]bool{}

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return apierrors.NewInternalError(fmt.Errorf("access check: %w", err))
	}
	extra := make(map[string]authorizationv1.ExtraValue, len(req.UserInfo.Extra))
	for k, v := range req.UserInfo.Extra {
		extra[k] = authorizationv1.ExtraValue(v)
	}

	var errs field.ErrorList
	for _, chk := range checks {
		allowed, done := results[chk.attrs]
		if !done {
			sar := &authorizationv1.SubjectAccessReview{
				Spec: authorizationv1.SubjectAccessReviewSpec{
					User:               req.UserInfo.Username,
					Groups:             req.UserInfo.Groups,
					UID:                req.UserInfo.UID,
					Extra:              extra,
					ResourceAttributes: &chk.attrs,
				},
			}
			if err := c.Create(ctx, sar); err != nil {
				return apierrors.NewInternalError(fmt.Errorf("access check: %w", err))
			}
			allowed = sar.Status.Allowed
			results[chk.attrs] = allowed
		}
		if !allowed {
			a := chk.attrs
			errs = append(errs, field.Forbidden(chk.path, fmt.Sprintf("user %q is not allowed to %s %s in namespace %q",
				req.UserInfo.Username, a.Verb, a.Resource, a.Namespace)))
		}
	}
	return errs.ToAggregate()
}

// refAccess checks the whole referenced namespace rather than the named CR,
// because component Services have fixed names per namespace and the operator
// may contact them regardless of which CR is referenced.
func refAccess(ns string, p *field.Path, verb, resource string, ref *ServiceReferenceRef) []accessCheck {
	if ref == nil || ref.Namespace == ns {
		return nil
	}
	return []accessCheck{{p.Child("ref"), authorizationv1.ResourceAttributes{
		Verb:      verb,
		Group:     GroupVersion.Group,
		Resource:  resource,
		Namespace: ref.Namespace,
	}}}
}

func (s *TufSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	out := make([]accessCheck, 0, len(s.Fulcio)+len(s.Rekor)+len(s.Ctlog)+len(s.Tsa))
	for i := range s.Fulcio {
		out = append(out, refAccess(ns, p.Child("fulcio").Index(i), "get", resFulcios, s.Fulcio[i].Ref)...)
	}
	for i := range s.Rekor {
		out = append(out, refAccess(ns, p.Child("rekor").Index(i), "get", resRekors, s.Rekor[i].Ref)...)
	}
	for i := range s.Ctlog {
		out = append(out, refAccess(ns, p.Child("ctlog").Index(i), "get", resCtlogs, s.Ctlog[i].Ref)...)
	}
	for i := range s.Tsa {
		out = append(out, refAccess(ns, p.Child("tsa").Index(i), "get", resTimestampAuthorities, s.Tsa[i].Ref)...)
	}
	return out
}

func (s *RekorSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("trillian"), "update", resTrillians, s.Trillian.Ref),
		refAccess(ns, p.Child("monitoring", "tuf"), "get", resTufs, s.Monitoring.Tuf.Ref),
	)
}

func (s *CTlogSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("trillian"), "update", resTrillians, s.Trillian.Ref),
		refAccess(ns, p.Child("fulcio"), "get", resFulcios, s.Fulcio.Ref),
		refAccess(ns, p.Child("monitoring", "tuf"), "get", resTufs, s.Monitoring.Tuf.Ref),
	)
}

func (s *FulcioSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return refAccess(ns, p.Child("ctlog"), "get", resCtlogs, s.Ctlog.Ref)
}

func (s *ConsoleSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("ui", "rekor"), "get", resRekors, s.UI.Rekor.Ref),
		refAccess(ns, p.Child("api", "tuf"), "get", resTufs, s.Api.Tuf.Ref),
	)
}

func (s *SecuresignSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		s.Rekor.accessChecks(ns, p.Child("rekor")),
		s.Fulcio.accessChecks(ns, p.Child("fulcio")),
		s.Tuf.accessChecks(ns, p.Child("tuf")),
		s.Ctlog.accessChecks(ns, p.Child("ctlog")),
	)
}

var specPath = field.NewPath("spec")

func (o *Securesign) accessChecks() []accessCheck { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Tuf) accessChecks() []accessCheck        { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Rekor) accessChecks() []accessCheck      { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *CTlog) accessChecks() []accessCheck      { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Fulcio) accessChecks() []accessCheck     { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Console) accessChecks() []accessCheck    { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Trillian) accessChecks() []accessCheck   { return nil }
func (o *TimestampAuthority) accessChecks() []accessCheck {
	return nil
}
