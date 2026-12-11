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

package fulcio

import (
	"context"

	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/action/tlsadherence"
	"github.com/securesign/operator/internal/action/transitions"
	"github.com/securesign/operator/internal/action/trustmaterial"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/controller"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"

	olpredicate "github.com/operator-framework/operator-lib/predicate"
	ctlogActions "github.com/securesign/operator/internal/controller/ctlog/actions"
	"github.com/securesign/operator/internal/controller/fulcio/actions"
	_ "github.com/securesign/operator/internal/controller/fulcio/serviceresolver"
	v12 "k8s.io/api/core/v1"
	v13 "k8s.io/api/networking/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/event"

	v1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	crpredicate "sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/predicate"
	ctrlutil "github.com/securesign/operator/internal/utils/controller"
)

// fulcioReconciler reconciles a Fulcio object
type fulcioReconciler struct {
	client.Client
	scheme   *runtime.Scheme
	recorder events.EventRecorder
}

func NewReconciler(c client.Client, scheme *runtime.Scheme, recorder events.EventRecorder) controller.Controller {
	return &fulcioReconciler{
		Client:   kubernetes.WithFieldManager(c, kubernetes.FieldManager+"/fulcio-controller"),
		scheme:   scheme,
		recorder: recorder,
	}
}

//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=fulcios,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=fulcios/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=fulcios/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the Fulcio object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.1/pkg/reconcile
func (r *fulcioReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {

	var instance rhtasv1.Fulcio
	log := ctrllog.FromContext(ctx)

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
		log.Info("namespace is marked for deletion, stopping reconciliation", "namespace", req.Namespace)
		return ctrl.Result{}, nil
	}

	target := instance.DeepCopy()
	conditionSupplier := func(instance *rhtasv1.Fulcio) []string {
		conditions := []string{actions.CertCondition, trustmaterial.TrustMaterialCondition}
		if instance.Spec.Signer.Type == rhtasv1.SignerTypePKCS11 {
			conditions = append(conditions, actions.PKCS11Condition)
		}
		return fipsutil.AppendFIPSCondition(conditions)
	}
	acs := []action.Action[*rhtasv1.Fulcio]{
		transitions.NewToPendingPhaseAction[*rhtasv1.Fulcio](),
		transitions.NewEnsureConditionsAction[*rhtasv1.Fulcio](conditionSupplier),
		actions.NewFIPSValidationAction(),
		actions.NewEnsurePKCS11ConfigAction(),
		actions.NewGenerateSignerAction(),
		actions.NewResolveKMSSignerAction(),
		tlsadherence.NewAction[*rhtasv1.Fulcio]("fulcio", tlsadherence.CanHonourClusterTLSProfile[*rhtasv1.Fulcio]),
		transitions.NewToCreatePhaseAction[*rhtasv1.Fulcio](),
		actions.NewRBACAction(),
		actions.NewServerConfigAction(),
		actions.NewDeployAction(),
		actions.NewCreateMonitorAction(),
		actions.NewServiceAction(),
		actions.NewIngressAction(),
		actions.NewStatusUrlAction(),
		transitions.NewToInitializePhaseAction[*rhtasv1.Fulcio](),
		actions.NewRolloutCheckAction(),
		actions.NewResolvePubKeyAction(),
		transitions.NewToReadyPhaseAction[*rhtasv1.Fulcio](),
	}

	for _, a := range acs {
		a.InjectClient(r.Client)
		a.InjectLogger(log.WithName(a.Name()))
		a.InjectRecorder(r.recorder)

		if a.CanHandle(ctx, target) {
			log.V(2).Info("Executing " + a.Name())
			result := a.Handle(ctx, target)
			if result != nil {
				return result.Result, result.Err
			}
		}
	}
	return reconcile.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *fulcioReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Filter out with the pause annotation.
	pause, err := olpredicate.NewPause[client.Object](annotations.PausedReconciliation)
	if err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		WithEventFilter(pause).
		For(&rhtasv1.Fulcio{}, builder.WithPredicates(predicate.ConfigurationChangedOnFailurePredicate[*rhtasv1.Fulcio]())).
		Owns(&v1.Deployment{}).
		Owns(&v12.Service{}).
		Owns(&v13.Ingress{}).
		Watches(&rhtasv1.CTlog{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceRefWatch(mgr.GetClient(), &rhtasv1.FulcioList{}, func(o client.Object) rhtasv1.ServiceReference {
				return o.(*rhtasv1.Fulcio).Spec.Ctlog
			}),
		), builder.WithPredicates(crpredicate.Or(
			predicate.ConditionChangedPredicate[*rhtasv1.CTlog](ctlogActions.TLSCondition),
			// Trigger Fulcio reconciliation when CTlog's active shard prefix changes
			ctlogStatusLogsChangedPredicate(),
		))).
		Watches(&rhtasv1.ServiceReferenceGrant{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceReferenceGrantWatch(mgr.GetClient(), &rhtasv1.FulcioList{}),
		)).
		Complete(r)
}

// ctlogStatusLogsChangedPredicate triggers when CTlog's status.Logs changes (e.g., active shard prefix changes).
func ctlogStatusLogsChangedPredicate() crpredicate.Predicate {
	return crpredicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldCTlog, ok1 := e.ObjectOld.(*rhtasv1.CTlog)
			newCTlog, ok2 := e.ObjectNew.(*rhtasv1.CTlog)
			if !ok1 || !ok2 {
				return true
			}
			return !equality.Semantic.DeepEqual(oldCTlog.Status.Logs, newCTlog.Status.Logs)
		},
	}
}
