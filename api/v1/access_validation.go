package v1

import (
	"context"
	"fmt"
	"slices"
	"strings"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// Resource names of component CRs that a ServiceReferenceRef can point to.
const (
	resFulcios              = "fulcios"
	resRekors               = "rekors"
	resCtlogs               = "ctlogs"
	resTufs                 = "tufs"
	resTrillians            = "trillians"
	resTimestampAuthorities = "timestampauthorities"
)

// accessCheck is a permission the requesting user must hold for a spec field to be
// accepted, because the operator acts on that field with its own privileges.
//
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

// accessValidator rejects spec fields that would make the operator act beyond the
// requesting user's own RBAC:
//   - a ServiceReferenceRef to another namespace requires get on the referenced CR,
//   - enabling a ServiceMonitor requires create on servicemonitors in the namespace.
//
// Checks already satisfied by the old object are skipped on update.
//
// +kubebuilder:object:generate=false
//
//nolint:kubeapilinter // internal helper, not an API type
type accessValidator[T accessChecker] struct {
	client client.Client
}

func (v *accessValidator[T]) ValidateCreate(ctx context.Context, obj T) (admission.Warnings, error) {
	return nil, validateAccess(ctx, v.client, obj.accessChecks(), nil)
}

func (v *accessValidator[T]) ValidateUpdate(ctx context.Context, oldObj, newObj T) (admission.Warnings, error) {
	return nil, validateAccess(ctx, v.client, newObj.accessChecks(), oldObj.accessChecks())
}

func (v *accessValidator[T]) ValidateDelete(context.Context, T) (admission.Warnings, error) {
	return nil, nil
}

func validateAccess(ctx context.Context, c client.Client, checks, oldChecks []accessCheck) error {
	if len(checks) == 0 {
		return nil
	}
	// a check is skipped only when the same field already required the same
	// permission on the old object; review results are shared between fields
	type key struct {
		path  string
		attrs authorizationv1.ResourceAttributes
	}
	old := map[key]bool{}
	for _, o := range oldChecks {
		old[key{o.path.String(), o.attrs}] = true
	}
	results := map[authorizationv1.ResourceAttributes]bool{}

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("access check: %w", err)
	}
	extra := make(map[string]authorizationv1.ExtraValue, len(req.UserInfo.Extra))
	for k, v := range req.UserInfo.Extra {
		extra[k] = authorizationv1.ExtraValue(v)
	}

	var errs field.ErrorList
	for _, chk := range checks {
		if old[key{chk.path.String(), chk.attrs}] {
			continue
		}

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
				return fmt.Errorf("access check: %w", err)
			}
			allowed = sar.Status.Allowed
			results[chk.attrs] = allowed
		}
		if !allowed {
			a := chk.attrs
			errs = append(errs, field.Forbidden(chk.path, fmt.Sprintf("user %q is not allowed to %s %s %s",
				req.UserInfo.Username, a.Verb, a.Resource, strings.TrimSuffix(a.Namespace+"/"+a.Name, "/"))))
		}
	}
	return errs.ToAggregate()
}

// refAccess requires verb on a ServiceReferenceRef target in another namespace.
// Reading is enough for refs the operator only resolves; refs the operator writes
// through (Trillian tree creation) require update.
func refAccess(ns string, p *field.Path, verb, resource string, ref *ServiceReferenceRef) []accessCheck {
	if ref == nil || ref.Namespace == ns {
		return nil
	}
	return []accessCheck{{p.Child("ref"), authorizationv1.ResourceAttributes{
		Verb:      verb,
		Group:     GroupVersion.Group,
		Resource:  resource,
		Namespace: ref.Namespace,
		Name:      ref.Name,
	}}}
}

// serviceMonitorAccess requires the permissions the operator uses to server-side
// apply a ServiceMonitor in the namespace.
func serviceMonitorAccess(ns string, p *field.Path, enabled bool) []accessCheck {
	if !enabled {
		return nil
	}
	out := make([]accessCheck, 0, 2)
	for _, verb := range []string{"create", "patch"} {
		out = append(out, accessCheck{p, authorizationv1.ResourceAttributes{
			Verb:      verb,
			Group:     "monitoring.coreos.com",
			Resource:  "servicemonitors",
			Namespace: ns,
		}})
	}
	return out
}

func monitoringAccess(ns string, p *field.Path, m *MonitoringConfig) []accessCheck {
	return serviceMonitorAccess(ns, p.Child("serviceMonitor", "enabled"), ptr.Deref(m.ServiceMonitor.Enabled, false))
}

// tlogMonitoringAccess also covers the separate ServiceMonitor of the transparency
// log monitor, which is created when both tlog monitoring and ServiceMonitor are on.
func tlogMonitoringAccess(ns string, p *field.Path, m *MonitoringWithTLogConfig) []accessCheck {
	sm := ptr.Deref(m.ServiceMonitor.Enabled, false)
	return slices.Concat(
		monitoringAccess(ns, p, &m.MonitoringConfig),
		serviceMonitorAccess(ns, p.Child("tlog", "enabled"), sm && ptr.Deref(m.TLog.Enabled, false)),
	)
}

func (s *TufSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	var out []accessCheck
	for i := range s.Fulcio {
		out = append(out, refAccess(ns, p.Child("fulcio").Index(i), "get", resFulcios, s.Fulcio[i].Ref)...)
	}
	for i := range s.Rekor {
		out = append(out, refAccess(ns, p.Child("rekor").Index(i), "get", resRekors, s.Rekor[i].Ref)...)
	}
	for i := range s.Ctlog {
		out = append(out, refAccess(ns, p.Child("ctlog").Index(i), "get", resCtlogs, s.Ctlog[i].Ref)...)
	}
	if s.Tsa != nil {
		for i := range *s.Tsa {
			out = append(out, refAccess(ns, p.Child("tsa").Index(i), "get", resTimestampAuthorities, (*s.Tsa)[i].Ref)...)
		}
	}
	return out
}

func (s *RekorSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("trillian"), "update", resTrillians, s.Trillian.Ref),
		refAccess(ns, p.Child("monitoring", "tuf"), "get", resTufs, s.Monitoring.Tuf.Ref),
		tlogMonitoringAccess(ns, p.Child("monitoring"), &s.Monitoring),
	)
}

func (s *CTlogSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("trillian"), "update", resTrillians, s.Trillian.Ref),
		refAccess(ns, p.Child("fulcio"), "get", resFulcios, s.Fulcio.Ref),
		refAccess(ns, p.Child("monitoring", "tuf"), "get", resTufs, s.Monitoring.Tuf.Ref),
		tlogMonitoringAccess(ns, p.Child("monitoring"), &s.Monitoring),
	)
}

func (s *FulcioSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("ctlog"), "get", resCtlogs, s.Ctlog.Ref),
		monitoringAccess(ns, p.Child("monitoring"), &s.Monitoring),
	)
}

func (s *ConsoleSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return slices.Concat(
		refAccess(ns, p.Child("ui", "rekor"), "get", resRekors, s.UI.Rekor.Ref),
		refAccess(ns, p.Child("api", "tuf"), "get", resTufs, s.Api.Tuf.Ref),
	)
}

func (s *TrillianSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return monitoringAccess(ns, p.Child("monitoring"), &s.Monitoring)
}

func (s *TimestampAuthoritySpec) accessChecks(ns string, p *field.Path) []accessCheck {
	return monitoringAccess(ns, p.Child("monitoring"), &s.Monitoring)
}

func (s *SecuresignSpec) accessChecks(ns string, p *field.Path) []accessCheck {
	out := slices.Concat(
		s.Rekor.accessChecks(ns, p.Child("rekor")),
		s.Fulcio.accessChecks(ns, p.Child("fulcio")),
		s.Trillian.accessChecks(ns, p.Child("trillian")),
		s.Tuf.accessChecks(ns, p.Child("tuf")),
		s.Ctlog.accessChecks(ns, p.Child("ctlog")),
	)
	if s.TimestampAuthority != nil {
		out = append(out, s.TimestampAuthority.accessChecks(ns, p.Child("tsa"))...)
	}
	return out
}

var specPath = field.NewPath("spec")

func (o *Securesign) accessChecks() []accessCheck { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Tuf) accessChecks() []accessCheck        { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Rekor) accessChecks() []accessCheck      { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *CTlog) accessChecks() []accessCheck      { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Fulcio) accessChecks() []accessCheck     { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Console) accessChecks() []accessCheck    { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *Trillian) accessChecks() []accessCheck   { return o.Spec.accessChecks(o.Namespace, specPath) }
func (o *TimestampAuthority) accessChecks() []accessCheck {
	return o.Spec.accessChecks(o.Namespace, specPath)
}
