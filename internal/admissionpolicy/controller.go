package admissionpolicy

import (
	"context"
	"errors"
	"fmt"

	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/labels"
	"github.com/securesign/operator/internal/utils/kubernetes"
	arv1 "k8s.io/api/admissionregistration/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// Writes are limited to the managed names; list and watch cannot be limited by
// name for more than one name, so they are read-only and cluster-wide.
//
//+kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies;validatingadmissionpolicybindings,verbs=create;get;list;watch
//+kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies;validatingadmissionpolicybindings,verbs=patch,resourceNames=rhtas-tufs-validation;rhtas-rekors-validation;rhtas-ctlogs-validation;rhtas-fulcios-validation;rhtas-consoles-validation;rhtas-securesigns-validation
//+kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,verbs=get,resourceNames=tufs.rhtas.redhat.com;rekors.rhtas.redhat.com;ctlogs.rhtas.redhat.com;fulcios.rhtas.redhat.com;consoles.rhtas.redhat.com;securesigns.rhtas.redhat.com

// CacheByObject restricts the informer cache for the policies and bindings to the
// objects managed by the operator.
func CacheByObject() map[client.Object]cache.ByObject {
	selector := k8slabels.SelectorFromSet(k8slabels.Set{labels.LabelAppPartOf: constants.AppName})
	return map[client.Object]cache.ByObject{
		&arv1.ValidatingAdmissionPolicy{}:        {Label: selector},
		&arv1.ValidatingAdmissionPolicyBinding{}: {Label: selector},
	}
}

// Ensure applies the policies and their bindings with server-side apply. Each pair
// is owned by the CRD it guards, so garbage collection removes it with the CRD.
func Ensure(ctx context.Context, cl client.Client) error {
	errs := make([]error, 0, len(policies))
	for _, p := range policies {
		errs = append(errs, ensure(ctx, cl, p))
	}
	return errors.Join(errs...)
}

func ensure(ctx context.Context, cl client.Client, p referencePolicy) error {
	var crd apiextensionsv1.CustomResourceDefinition
	if err := cl.Get(ctx, client.ObjectKey{Name: p.crdName()}, &crd); err != nil {
		return fmt.Errorf("get CustomResourceDefinition %q: %w", p.crdName(), err)
	}
	// blockOwnerDeletion stays unset to avoid requiring permissions on customresourcedefinitions/finalizers.
	owner := metav1ac.OwnerReference().
		WithAPIVersion(apiextensionsv1.SchemeGroupVersion.String()).
		WithKind("CustomResourceDefinition").
		WithName(crd.Name).
		WithUID(crd.UID)

	policy := &arv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: p.name()}}
	if _, err := kubernetes.Apply(ctx, cl, p.policyConfig(owner), policy); err != nil {
		return fmt.Errorf("apply ValidatingAdmissionPolicy %q: %w", p.name(), err)
	}
	binding := &arv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: p.name()}}
	if _, err := kubernetes.Apply(ctx, cl, p.bindingConfig(owner), binding); err != nil {
		return fmt.Errorf("apply ValidatingAdmissionPolicyBinding %q: %w", p.name(), err)
	}
	return nil
}

// SetupWithManager applies the policies once the manager starts and re-applies them
// when a policy or binding drifts or is deleted.
func SetupWithManager(mgr ctrl.Manager) error {
	cl := kubernetes.WithFieldManager(mgr.GetClient(), kubernetes.FieldManager+"/admissionpolicy-controller")
	initial := make(chan event.GenericEvent, 1)
	initial <- event.GenericEvent{Object: &arv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: policies[0].name()}}}

	return ctrl.NewControllerManagedBy(mgr).
		Named("admissionpolicy").
		For(&arv1.ValidatingAdmissionPolicy{}).
		Watches(&arv1.ValidatingAdmissionPolicyBinding{}, &handler.EnqueueRequestForObject{}).
		WatchesRawSource(source.Channel(initial, &handler.EnqueueRequestForObject{})).
		Complete(reconcile.Func(func(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
			return reconcile.Result{}, Ensure(ctx, cl)
		}))
}
