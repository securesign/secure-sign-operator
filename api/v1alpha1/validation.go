package v1alpha1

import (
	"context"
	"fmt"

	authorizationv1 "k8s.io/api/authorization/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func checkServiceMonitorRBAC(ctx context.Context, c client.Client, namespace string) error {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("unable to retrieve admission request: %w", err)
	}

	extra := make(map[string]authorizationv1.ExtraValue, len(req.UserInfo.Extra))
	for k, v := range req.UserInfo.Extra {
		extra[k] = authorizationv1.ExtraValue(v)
	}

	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   req.UserInfo.Username,
			UID:    req.UserInfo.UID,
			Groups: req.UserInfo.Groups,
			Extra:  extra,
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "create",
				Group:     "monitoring.coreos.com",
				Resource:  "servicemonitors",
			},
		},
	}

	if err := c.Create(ctx, sar); err != nil {
		return fmt.Errorf("unable to check ServiceMonitor permissions: %w", err)
	}

	if !sar.Status.Allowed {
		return fmt.Errorf("user %q does not have permission to create ServiceMonitor resources in namespace %q; set spec.monitoring.enabled=false or request monitoring RBAC",
			req.UserInfo.Username, namespace)
	}
	return nil
}
