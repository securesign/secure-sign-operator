package v1alpha1

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-rhtas-redhat-com-v1alpha1-rekor,mutating=false,failurePolicy=fail,sideEffects=None,groups=rhtas.redhat.com,resources=rekors,verbs=create;update,versions=v1alpha1,name=vrekor.kb.io,admissionReviewVersions=v1

// +kubebuilder:object:generate=false
type RekorValidator struct {
	Client client.Client
}

func SetupRekorWebhookWithManager(mgr ctrl.Manager) error {
	return builder.WebhookManagedBy(mgr, &Rekor{}).
		WithValidator(&RekorValidator{Client: mgr.GetClient()}).
		Complete()
}

func (v *RekorValidator) ValidateCreate(ctx context.Context, obj *Rekor) (admission.Warnings, error) {
	if obj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, obj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *RekorValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *Rekor) (admission.Warnings, error) {
	if newObj.Spec.Monitoring.Enabled && !oldObj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, newObj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *RekorValidator) ValidateDelete(_ context.Context, _ *Rekor) (admission.Warnings, error) {
	return nil, nil
}
