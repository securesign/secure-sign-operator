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

package rekor

import (
	"context"

	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/action/tlsadherence"
	"github.com/securesign/operator/internal/action/transitions"
	"github.com/securesign/operator/internal/action/trustmaterial"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/controller"
	redis "github.com/securesign/operator/internal/controller/rekor/actions/searchIndex/redis/actions"
	"github.com/securesign/operator/internal/utils"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	"github.com/securesign/operator/internal/utils/kubernetes"
	"k8s.io/apimachinery/pkg/types"

	olpredicate "github.com/operator-framework/operator-lib/predicate"
	actions2 "github.com/securesign/operator/internal/controller/rekor/actions"
	backfillredis "github.com/securesign/operator/internal/controller/rekor/actions/backfillRedis"
	"github.com/securesign/operator/internal/controller/rekor/actions/monitor"
	"github.com/securesign/operator/internal/controller/rekor/actions/server"
	"github.com/securesign/operator/internal/controller/rekor/actions/ui"
	_ "github.com/securesign/operator/internal/controller/rekor/serviceresolver"
	v13 "k8s.io/api/core/v1"
	v1 "k8s.io/api/networking/v1"
	"k8s.io/client-go/tools/events"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/controller/predicate"
	_ "github.com/securesign/operator/internal/controller/rekor/serviceresolver"
	ctrlutil "github.com/securesign/operator/internal/utils/controller"
	v12 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	crpredicate "sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// rekorReconciler reconciles a Rekor object
type rekorReconciler struct {
	client.Client
	scheme   *runtime.Scheme
	recorder events.EventRecorder
}

func NewReconciler(c client.Client, scheme *runtime.Scheme, recorder events.EventRecorder) controller.Controller {
	return &rekorReconciler{
		Client:   kubernetes.WithFieldManager(c, kubernetes.FieldManager+"/rekor-controller"),
		scheme:   scheme,
		recorder: recorder,
	}
}

//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=rekors,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=rekors/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=rekors/finalizers,verbs=update
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=consoles,verbs=get;create;update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the Rekor object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.1/pkg/reconcile
func (r *rekorReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var instance rhtasv1.Rekor
	log := ctrllog.FromContext(ctx)

	if err := r.Get(ctx, req.NamespacedName, &instance); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	// Fetch the namespace
	var namespace v13.Namespace
	if err := r.Get(ctx, types.NamespacedName{Name: req.Namespace}, &namespace); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Check if the namespace is marked for deletion
	if !namespace.DeletionTimestamp.IsZero() {
		log.Info("namespace is marked for deletion, stopping reconciliation", "namespace", req.Namespace)
		return ctrl.Result{}, nil
	}

	target := instance.DeepCopy()
	conditionSupplier := func(rekor *rhtasv1.Rekor) []string {
		components := fipsutil.AppendFIPSCondition([]string{actions2.ServerCondition, actions2.SignerCondition, trustmaterial.TrustMaterialCondition})
		if utils.OptionalBool(rekor.Spec.SearchIndex.Create) {
			components = append(components, actions2.RedisCondition)
		}
		return components
	}
	actions := []action.Action[*rhtasv1.Rekor]{
		transitions.NewToPendingPhaseAction[*rhtasv1.Rekor](),
		transitions.NewEnsureConditionsAction[*rhtasv1.Rekor](conditionSupplier),

		ui.NewMigrationAction(),
		ui.NewCleanupAction(),

		redis.NewTlsAction(),
		redis.NewGeneratePasswordAction(),
		server.NewFIPSValidationAction(),
		server.NewGenerateSignerAction(),
		server.NewResolveKMSSignerAction(),

		tlsadherence.NewAction[*rhtasv1.Rekor]("rekor", tlsadherence.CanHonourClusterTLSProfile[*rhtasv1.Rekor]),
		transitions.NewToCreatePhaseAction[*rhtasv1.Rekor](),

		server.NewRBACAction(),
		redis.NewRBACAction(),
		backfillredis.NewRBACAction(),
		monitor.NewRBACAction(),

		server.NewShardingConfigAction(),
		server.NewResolveTreeAction(),
		server.NewCreatePvcAction(),
		server.NewDeployAction(),
		server.NewCreateServiceAction(),
		server.NewCreateMonitorAction(),
		server.NewIngressAction(),
		server.NewStatusUrlAction(),

		redis.NewDeployAction(),
		redis.NewCreateServiceAction(),

		backfillredis.NewBackfillRedisCronJobAction(),

		monitor.NewStatefulSetAction(),
		monitor.NewCreateServiceAction(),
		monitor.NewCreateMonitorAction(),

		transitions.NewToInitializePhaseAction[*rhtasv1.Rekor](),

		server.NewRolloutCheckAction(),
		server.NewResolvePubKeyAction(),
		redis.NewRolloutCheckAction(),

		transitions.NewToReadyPhaseAction[*rhtasv1.Rekor](),
	}

	for _, a := range actions {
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
func (r *rekorReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Filter out with the pause annotation.
	pause, err := olpredicate.NewPause[client.Object](annotations.PausedReconciliation)
	if err != nil {
		return err
	}

	return ctrl.NewControllerManagedBy(mgr).
		WithEventFilter(pause).
		For(&rhtasv1.Rekor{}, builder.WithPredicates(predicate.ConfigurationChangedOnFailurePredicate[*rhtasv1.Rekor]())).
		Owns(&v12.Deployment{}).
		Owns(&v12.StatefulSet{}).
		Owns(&v13.Service{}).
		Owns(&v1.Ingress{}).
		Owns(&batchv1.CronJob{}).
		Watches(&rhtasv1.Trillian{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceRefWatch(mgr.GetClient(), &rhtasv1.RekorList{}, func(o client.Object) rhtasv1.ServiceReference {
				return o.(*rhtasv1.Rekor).Spec.Trillian
			}),
		), builder.WithPredicates(crpredicate.GenerationChangedPredicate{})).
		Watches(&rhtasv1.Tuf{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceRefWatch(mgr.GetClient(), &rhtasv1.RekorList{}, func(o client.Object) rhtasv1.ServiceReference {
				return o.(*rhtasv1.Rekor).Spec.Monitoring.Tuf
			}),
		), builder.WithPredicates(crpredicate.GenerationChangedPredicate{})).
		Watches(&rhtasv1.ServiceReferenceGrant{}, handler.EnqueueRequestsFromMapFunc(
			ctrlutil.ServiceReferenceGrantWatch(mgr.GetClient(), &rhtasv1.RekorList{}),
		)).
		Complete(r)
}
