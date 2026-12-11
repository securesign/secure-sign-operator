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

package tuf

import (
	"context"
	"time"

	olpredicate "github.com/operator-framework/operator-lib/predicate"
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	"github.com/securesign/operator/internal/action/tlsadherence"
	"github.com/securesign/operator/internal/action/transitions"
	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/controller"
	"github.com/securesign/operator/internal/controller/predicate"
	"github.com/securesign/operator/internal/controller/tuf/actions"
	"github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	"github.com/securesign/operator/internal/utils/kubernetes"
	v1 "k8s.io/api/apps/v1"
	v12 "k8s.io/api/core/v1"
	v13 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const DebugLevel int = 1

const expiryMonitoringRetryDelay = 30 * time.Second

// tufReconciler reconciles a Tuf object
type tufReconciler struct {
	client.Client
	scheme    *runtime.Scheme
	recorder  events.EventRecorder
	apiReader client.Reader
	// monitoringWatched records whether SetupWithManager could watch the
	// monitoring.coreos.com types. When it could not, the controller polls.
	monitoringWatched bool
}

func NewReconciler(c client.Client, scheme *runtime.Scheme, recorder events.EventRecorder) controller.Controller {
	return &tufReconciler{
		Client:    kubernetes.WithFieldManager(c, kubernetes.FieldManager+"/tuf-controller"),
		scheme:    scheme,
		recorder:  recorder,
		apiReader: c,
	}
}

//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=tufs,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=tufs/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=rhtas.redhat.com,resources=tufs/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// TODO(user): Modify the Reconcile function to compare the state specified by
// the Tuf object against the actual cluster state, and then
// perform operations to make the cluster state reflect the state specified by
// the user.
//
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.14.1/pkg/reconcile
func (r *tufReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rlog := log.FromContext(ctx).WithName("controller").WithName("tuf")

	// Fetch the Tuf instance
	instance := &rhtasv1.Tuf{}

	if err := r.Get(ctx, req.NamespacedName, instance); err != nil {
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
	conditionSupplier := func(tuf *rhtasv1.Tuf) []string {
		activeKeys := trustroot.ActiveKeys(tuf)
		conditions := make([]string, 0, len(activeKeys)+1)
		for _, k := range activeKeys {
			conditions = append(conditions, k.String())
		}
		conditions = append(conditions, constants.RepositoryCondition)
		return fipsutil.AppendFIPSCondition(conditions)
	}
	expiryMonitoring := actions.NewExpiryMonitoringAction(r.apiReader)
	acs := []action.Action[*rhtasv1.Tuf]{
		transitions.NewToPendingPhaseAction[*rhtasv1.Tuf](),
		transitions.NewEnsureConditionsAction[*rhtasv1.Tuf](conditionSupplier),

		actions.NewResolveKeysAction(),
		actions.NewFIPSValidationAction(),
		tlsadherence.NewAction[*rhtasv1.Tuf]("tuf", tlsadherence.CanHonourClusterTLSProfile[*rhtasv1.Tuf]),
		transitions.NewToCreatePhaseAction[*rhtasv1.Tuf](),
		actions.NewRBACInitJobAction(),
		actions.NewRBACAction(),
		actions.NewCreatePvcAction(),
		actions.NewInitJobAction(),
		actions.NewDeployAction(),
		actions.NewServiceAction(),
		expiryMonitoring,
		actions.NewIngressAction(),
		actions.NewStatusUrlAction(),

		transitions.NewToInitializePhaseAction[*rhtasv1.Tuf](),

		actions.NewRolloutCheckAction(),

		// run after the initialize action to ensure the repository is running also in case of the failed migration (do not fail to soon)
		actions.NewMigrationJobAction(),

		transitions.NewToReadyPhaseAction[*rhtasv1.Tuf](),
	}

	for _, a := range acs {
		a.InjectClient(r.Client)
		a.InjectLogger(rlog.WithName(a.Name()))
		a.InjectRecorder(r.recorder)

		if a.CanHandle(ctx, target) {
			rlog.V(2).Info("Executing " + a.Name())
			result := a.Handle(ctx, target)
			if result != nil {
				if expiryMonitoring.NeedsRetry() {
					return retryExpiryMonitoring(result)
				}
				return result.Result, result.Err
			}
		}
	}
	if expiryMonitoring.NeedsRetry() {
		return retryExpiryMonitoring(nil)
	}
	if actions.ExpiryMonitoringAvailable() && target.ExpiryAlertingEnabled() {
		if !r.monitoringWatched {
			// The Prometheus Operator CRDs were absent when the manager started, so
			// nothing notifies us. Poll to pick up a later install and to restore
			// deleted monitoring resources.
			return reconcile.Result{RequeueAfter: 10 * time.Minute}, nil
		}
		// Recheck periodically in case a watch event was missed.
		return reconcile.Result{RequeueAfter: time.Hour}, nil
	}
	return reconcile.Result{}, nil
}

func retryExpiryMonitoring(result *action.Result) (reconcile.Result, error) {
	if result == nil {
		return reconcile.Result{RequeueAfter: expiryMonitoringRetryDelay}, nil
	}
	next := result.Result
	// Preserve serving errors and any earlier retry requested by a serving action.
	if result.Err == nil && (!action.IsRequeue(result) || next.RequeueAfter > expiryMonitoringRetryDelay) {
		next.RequeueAfter = expiryMonitoringRetryDelay
	}
	return next, result.Err
}

// SetupWithManager sets up the controller with the Manager.
func (r *tufReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.apiReader = mgr.GetAPIReader()
	var (
		err error
	)

	// Filter out with the pause annotation.
	pause, err := olpredicate.NewPause[client.Object](annotations.PausedReconciliation)
	if err != nil {
		return err
	}

	controllerBuilder := ctrl.NewControllerManagedBy(mgr).
		WithEventFilter(pause).
		For(&rhtasv1.Tuf{}, builder.WithPredicates(predicate.ConfigurationChangedOnFailurePredicate[*rhtasv1.Tuf]())).
		Owns(&v1.Deployment{}).
		Owns(&v12.Service{}).
		Owns(&v13.Ingress{})

	// Watch the generated monitoring resources so a deleted ServiceMonitor or
	// PrometheusRule is restored at once. The types are optional, and a watch on
	// a type the cluster does not serve would stop the manager, so register the
	// watches only when discovery finds them.
	if actions.ExpiryMonitoringAvailable() && !actions.MonitoringAPIMissing(mgr.GetRESTMapper()) {
		for _, kind := range actions.MonitoringKinds {
			controllerBuilder = controllerBuilder.Owns(actions.MonitoringObject(kind))
		}
		r.monitoringWatched = true
	}

	return controllerBuilder.Complete(r)
}
