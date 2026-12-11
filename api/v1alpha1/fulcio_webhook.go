package v1alpha1

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-rhtas-redhat-com-v1alpha1-fulcio,mutating=false,failurePolicy=fail,sideEffects=None,groups=rhtas.redhat.com,resources=fulcios,verbs=create;update,versions=v1alpha1,name=vfulcio.kb.io,admissionReviewVersions=v1

// +kubebuilder:object:generate=false
type FulcioValidator struct {
	Client client.Client
}

func SetupFulcioWebhookWithManager(mgr ctrl.Manager) error {
	return builder.WebhookManagedBy(mgr, &Fulcio{}).
		WithValidator(&FulcioValidator{Client: mgr.GetClient()}).
		Complete()
}

func (v *FulcioValidator) ValidateCreate(ctx context.Context, obj *Fulcio) (admission.Warnings, error) {
	if obj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, obj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *FulcioValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *Fulcio) (admission.Warnings, error) {
	if newObj.Spec.Monitoring.Enabled && !oldObj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, newObj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *FulcioValidator) ValidateDelete(_ context.Context, _ *Fulcio) (admission.Warnings, error) {
	return nil, nil
}
