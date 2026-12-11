package v1alpha1

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-rhtas-redhat-com-v1alpha1-timestampauthority,mutating=false,failurePolicy=fail,sideEffects=None,groups=rhtas.redhat.com,resources=timestampauthorities,verbs=create;update,versions=v1alpha1,name=vtimestampauthority.kb.io,admissionReviewVersions=v1

// +kubebuilder:object:generate=false
type TimestampAuthorityValidator struct {
	Client client.Client
}

func SetupTimestampAuthorityWebhookWithManager(mgr ctrl.Manager) error {
	return builder.WebhookManagedBy(mgr, &TimestampAuthority{}).
		WithValidator(&TimestampAuthorityValidator{Client: mgr.GetClient()}).
		Complete()
}

func (v *TimestampAuthorityValidator) ValidateCreate(ctx context.Context, obj *TimestampAuthority) (admission.Warnings, error) {
	if obj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, obj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *TimestampAuthorityValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *TimestampAuthority) (admission.Warnings, error) {
	if newObj.Spec.Monitoring.Enabled && !oldObj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, newObj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *TimestampAuthorityValidator) ValidateDelete(_ context.Context, _ *TimestampAuthority) (admission.Warnings, error) {
	return nil, nil
}
