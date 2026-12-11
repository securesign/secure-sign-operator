package v1alpha1

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-rhtas-redhat-com-v1alpha1-trillian,mutating=false,failurePolicy=fail,sideEffects=None,groups=rhtas.redhat.com,resources=trillians,verbs=create;update,versions=v1alpha1,name=vtrillian.kb.io,admissionReviewVersions=v1

// +kubebuilder:object:generate=false
type TrillianValidator struct {
	Client client.Client
}

func SetupTrillianWebhookWithManager(mgr ctrl.Manager) error {
	return builder.WebhookManagedBy(mgr, &Trillian{}).
		WithValidator(&TrillianValidator{Client: mgr.GetClient()}).
		Complete()
}

func (v *TrillianValidator) ValidateCreate(ctx context.Context, obj *Trillian) (admission.Warnings, error) {
	if obj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, obj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *TrillianValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *Trillian) (admission.Warnings, error) {
	if newObj.Spec.Monitoring.Enabled && !oldObj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, newObj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *TrillianValidator) ValidateDelete(_ context.Context, _ *Trillian) (admission.Warnings, error) {
	return nil, nil
}
