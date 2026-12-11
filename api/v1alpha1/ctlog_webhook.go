package v1alpha1

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

//+kubebuilder:webhook:path=/validate-rhtas-redhat-com-v1alpha1-ctlog,mutating=false,failurePolicy=fail,sideEffects=None,groups=rhtas.redhat.com,resources=ctlogs,verbs=create;update,versions=v1alpha1,name=vctlog.kb.io,admissionReviewVersions=v1

// +kubebuilder:object:generate=false
type CTlogValidator struct {
	Client client.Client
}

func SetupCTlogWebhookWithManager(mgr ctrl.Manager) error {
	return builder.WebhookManagedBy(mgr, &CTlog{}).
		WithValidator(&CTlogValidator{Client: mgr.GetClient()}).
		Complete()
}

func (v *CTlogValidator) ValidateCreate(ctx context.Context, obj *CTlog) (admission.Warnings, error) {
	if obj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, obj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *CTlogValidator) ValidateUpdate(ctx context.Context, oldObj, newObj *CTlog) (admission.Warnings, error) {
	if newObj.Spec.Monitoring.Enabled && !oldObj.Spec.Monitoring.Enabled {
		if err := checkServiceMonitorRBAC(ctx, v.Client, newObj.Namespace); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (v *CTlogValidator) ValidateDelete(_ context.Context, _ *CTlog) (admission.Warnings, error) {
	return nil, nil
}
