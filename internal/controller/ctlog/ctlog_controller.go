/*
Copyright 2023.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package ctlog

import (
	"context"

	olpredicate "github.com/operator-framework/operator-lib/predicate"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/action/tlsadherence"
	"github.com/securesign/operator/internal/action/transitions"
	"github.com/securesign/operator/internal/action/trustmaterial"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/constants"
	"github.com/securesign/operator/internal/controller"
	"github.com/securesign/operator/internal/utils/kubernetes"

	"github.com/securesign/operator/internal/controller/ctlog/actions"
	ctlogutils "github.com/securesign/operator/internal/controller/ctlog/utils"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	v12 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	v1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	crpredicate "sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/ctlog/actions/monitor"
	_ "github.com/securesign/operator/internal/controller/ctlog/serviceresolver"
	tasPredicate "github.com/securesign/operator/internal/controller/predicate"
	ctrlutil "github.com/securesign/operator/internal/utils/controller"
)

// ctlogReconciler reconciles a CTlog object
type ctlogReconciler struct {
	client.Client
	scheme   *runtime.Scheme
	recorder events.EventRecorder
}

func NewReconciler(c client.Client, scheme *runtime.Scheme, recorder events.EventRecorder) controller.Controller {
	return &ctlogReconciler{
		Client:   kubernetes.WithFieldManager(c, kubernetes.FieldManager+"/ctlog-controller"),
		scheme:   scheme,
		recorder: recorder,
	}
}

//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=ctlogs,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=ctlogs/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=ctlogs/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the CTlog object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.1/pkg/reconcile
func (r *ctlogReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {

	var instance rhtasv1.CTlog
	rlog := log.FromContext(ctx)

	if err := r.Get(ctx, req.NamespacedName, &instance); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	// Fetch the namespace
	var namespace v12.Namespace
	if err := r.Get(ctx, types.NamespacedName{Name: req.Namespace}, &namespace); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Check if the namespace is marked for deletion
	if !namespace.DeletionTimestamp.IsZero() {
		rlog.Info("namespace is marked for deletion, stopping reconciliation", "namespace", req.Namespace)
		return ctrl.Result{}, nil
	}

	target := instance.DeepCopy()
	conditionSupplier := func(instance *rhtasv1.CTlog) []string {
		conditions := []string{actions.CertCondition, actions.SignerCondition, actions.ConfigCondition, actions.TLSCondition, trustmaterial.TrustMaterialCondition}
		signerType := rhtasv1.SignerTypeFile // default
		if activeLog := ctlogutils.ActiveLog(instance.Spec.Logs); activeLog != nil && activeLog.Signer != nil {
			signerType = activeLog.Signer.Type
		}
		if signerType == rhtasv1.SignerTypePKCS11 {
			conditions = append(conditions, actions.PKCS11Condition)
		}
		return fipsutil.AppendFIPSCondition(conditions)
	}
	acs := []action.Action[*rhtasv1.CTlog]{
		transitions.NewToPendingPhaseAction[*rhtasv1.CTlog](),
		transitions.NewEnsureConditionsAction[*rhtasv1.CTlog](conditionSupplier),

		actions.NewTlsAction(),

		tlsadherence.NewAction[*rhtasv1.CTlog]("ctlog", tlsadherence.CanHonourClusterTLSProfile[*rhtasv1.CTlog]),
		transitions.NewToCreatePhaseAction[*rhtasv1.CTlog](),

		actions.NewAlignStatusLogsAction(),
		actions.NewEnsurePKCS11ConfigAction(),
		actions.NewHandleFulcioCertAction(),
		actions.NewFIPSValidationAction(),
		actions.NewGenerateSignerAction(),
		actions.NewResolveTreeAction(),
		actions.NewServerConfigAction(),

		actions.NewRBACAction(),
		actions.NewDeployAction(),
		actions.NewServiceAction(),
		actions.NewIngressAction(),
		actions.NewStatusUrlAction(),
		actions.NewCreateMonitorAction(),

		monitor.NewRBACAction(),
		monitor.NewStatefulSetAction(),
		monitor.NewCreateServiceAction(),
		monitor.NewCreateMonitorAction(),

		transitions.NewToInitializePhaseAction[*rhtasv1.CTlog](),

		actions.NewRolloutCheckAction(),
		actions.NewResolvePubKeyAction(),

		transitions.NewToReadyPhaseAction[*rhtasv1.CTlog](),
	}

	for _, a := range acs {
		rlog.V(2).Info("Executing " + a.Name())
		a.InjectClient(r.Client)
		a.InjectLogger(rlog.WithName(a.Name()))
		a.InjectRecorder(r.recorder)

		if a.CanHandle(ctx, target) {
			rlog.V(1).Info("Executing " + a.Name())
			result := a.Handle(ctx, target)
			if result != nil {
				return result.Result, result.Err
			}
		}
	}
	return reconcile.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *ctlogReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Filter out with the pause annotation.
	pause, err := olpredicate.NewPause[client.Object](annotations.PausedReconciliation)
	if err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		WithEventFilter(pause).
		For(&rhtasv1.CTlog{}, builder.WithPredicates(tasPredicate.ConfigurationChangedOnFailurePredicate[*rhtasv1.CTlog]())).
		Owns(&v1.Deployment{}).
		Owns(&v1.StatefulSet{}).
		Owns(&v12.Service{}).
		Owns(&networkingv1.Ingress{}).
		// receive update on Fulcio root cert change (pulled from status.certificateChain)
		Watches(&rhtasv1.Fulcio{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			list := &rhtasv1.CTlogList{}
			if err := mgr.GetClient().List(ctx, list, client.InNamespace(object.GetNamespace())); err != nil {
				return nil
			}
			requests := make([]reconcile.Request, len(list.Items))
			for i, k := range list.Items {
				requests[i] = reconcile.Request{NamespacedName: types.NamespacedName{Namespace: object.GetNamespace(), Name: k.Name}}
			}
			return requests
		}), builder.WithPredicates(crpredicate.Or(
			crpredicate.Funcs{
				UpdateFunc: func(e event.UpdateEvent) bool {
					oldF, ok1 := e.ObjectOld.(*rhtasv1.Fulcio)
					newF, ok2 := e.ObjectNew.(*rhtasv1.Fulcio)
					if !ok1 || !ok2 {
						return true
					}
					return oldF.Status.CertificateChain != newF.Status.CertificateChain
				},
			},
			tasPredicate.ConditionChangedPredicate[*rhtasv1.Fulcio](constants.ReadyCondition),
		))).
		// ServiceRef bindings
		Watches(&rhtasv1.Trillian{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceRefWatch(mgr.GetClient(), &rhtasv1.CTlogList{}, func(o client.Object) rhtasv1.ServiceReference {
				return o.(*rhtasv1.CTlog).Spec.Trillian
			}),
		), builder.WithPredicates(crpredicate.GenerationChangedPredicate{})).
		Watches(&rhtasv1.Tuf{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceRefWatch(mgr.GetClient(), &rhtasv1.CTlogList{}, func(o client.Object) rhtasv1.ServiceReference {
				return o.(*rhtasv1.CTlog).Spec.Monitoring.Tuf
			}),
		), builder.WithPredicates(crpredicate.GenerationChangedPredicate{})).
		Watches(&rhtasv1.ServiceReferenceGrant{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceReferenceGrantWatch(mgr.GetClient(), &rhtasv1.CTlogList{}),
		)).
		Complete(r)
}
